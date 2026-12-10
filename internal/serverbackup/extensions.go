package serverbackup

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/helantianshen/oss-sync/internal/models"
	"gorm.io/gorm"
)

var extensionRoots = [...]string{"plugins", "themes", "console-themes"}

// ExtensionRuntime suspends live plugin instances while their files and records are replaced.
type ExtensionRuntime interface {
	Unload(context.Context) error
	LoadEnabled(context.Context) error
}

func (m *Manager) SetExtensionRuntime(runtime ExtensionRuntime) {
	m.extensionRuntime = runtime
}

type extensionFile struct {
	Path       string `json:"path"`
	Hash       string `json:"sha256"`
	Size       int64  `json:"size"`
	Executable bool   `json:"executable,omitempty"`
}

type extensionSnapshot struct {
	Plugins      []models.ServerPlugin            `json:"plugins"`
	Associations []models.ServerPluginAssociation `json:"associations"`
	Files        []extensionFile                  `json:"files"`
}

func extensionEntry(key string) string { return "extensions/" + key }

func (s extensionSnapshot) validate() error {
	plugins := make(map[string]bool, len(s.Plugins))
	paths := make(map[string]bool, len(s.Files))
	for _, file := range s.Files {
		top, relative, ok := strings.Cut(file.Path, "/")
		hash, err := hex.DecodeString(file.Hash)
		key := strings.ToLower(file.Path)
		if !ok || relative == "" || !safePath(file.Path) || paths[key] ||
			(top != "plugins" && top != "themes" && top != "console-themes") ||
			(file.Executable && top != "plugins") || err != nil || len(hash) != sha256.Size || file.Size < 0 {
			return errors.New("invalid extension file metadata")
		}
		paths[key] = true
	}
	for _, plugin := range s.Plugins {
		id := strings.ToLower(plugin.ID)
		if !safePath(plugin.ID) || strings.Contains(plugin.ID, "/") || plugins[id] ||
			!paths["plugins/"+id+"/manifest.json"] {
			return fmt.Errorf("invalid extension backup record %q or missing package manifest", plugin.ID)
		}
		plugins[id] = true
	}
	for _, association := range s.Associations {
		if !plugins[strings.ToLower(association.PluginID)] {
			return errors.New("extension association has no installed plugin")
		}
	}
	return nil
}

func captureExtensions(ctx context.Context, db *gorm.DB, root *os.Root) (*extensionSnapshot, error) {
	data := &extensionSnapshot{}
	if err := find(db, &data.Plugins, &data.Associations); err != nil {
		return nil, err
	}
	for _, top := range extensionRoots {
		err := fs.WalkDir(root.FS(), top, func(key string, entry fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) && key == top {
				return nil
			}
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() {
				if path.Dir(key) == top && strings.HasPrefix(entry.Name(), ".") {
					return fs.SkipDir
				}
				return nil
			}
			if !safePath(key) || !entry.Type().IsRegular() {
				return fmt.Errorf("invalid extension entry %q", key)
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			source, err := root.Open(filepath.FromSlash(key))
			if err != nil {
				return err
			}
			defer source.Close()
			hash := sha256.New()
			n, err := io.Copy(hash, source)
			if err != nil {
				return err
			}
			data.Files = append(data.Files, extensionFile{Path: key, Hash: hex.EncodeToString(hash.Sum(nil)), Size: n,
				Executable: top == "plugins" && info.Mode().Perm()&0o111 != 0})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("backup %s: %w", top, err)
		}
	}
	return data, nil
}

func (s extensionSnapshot) stage(ctx context.Context, root *os.Root, dir string, blobs map[string]*zip.File) error {
	for _, name := range extensionRoots {
		if err := root.MkdirAll(filepath.FromSlash(path.Join(dir, "new", name)), 0o750); err != nil {
			return err
		}
	}
	if err := root.Mkdir(filepath.FromSlash(path.Join(dir, "old")), 0o700); err != nil {
		return err
	}
	for _, file := range s.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := path.Join(dir, "new", file.Path)
		if err := root.MkdirAll(filepath.FromSlash(path.Dir(key)), 0o750); err != nil {
			return err
		}
		mode := os.FileMode(0o640)
		if file.Executable {
			mode = 0o750
		}
		target, err := root.OpenFile(filepath.FromSlash(key), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		if err := errors.Join(readBlob(blobs[extensionEntry(file.Path)], target, file.Hash, file.Size), target.Close()); err != nil {
			return fmt.Errorf("restore extension %s: %w", file.Path, err)
		}
	}
	return nil
}

type extensionSwap struct {
	root *os.Root
	dir  string
	old  []string
	new  []string
}

func (s *extensionSwap) install() error {
	for _, name := range extensionRoots {
		info, err := s.root.Lstat(name)
		switch {
		case err == nil && info.IsDir():
			if err := s.root.Rename(name, filepath.FromSlash(path.Join(s.dir, "old", name))); err != nil {
				return err
			}
			s.old = append(s.old, name)
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("extension directory %s cannot be replaced: %v", name, err)
		}
		if err := s.root.Rename(filepath.FromSlash(path.Join(s.dir, "new", name)), name); err != nil {
			return err
		}
		s.new = append(s.new, name)
	}
	return nil
}

func (s *extensionSwap) rollback() error {
	var errs []error
	for _, name := range s.new {
		errs = append(errs, s.root.Rename(name, filepath.FromSlash(path.Join(s.dir, "new", name))))
	}
	for _, name := range s.old {
		errs = append(errs, s.root.Rename(filepath.FromSlash(path.Join(s.dir, "old", name)), name))
	}
	return errors.Join(errs...)
}

func restoreExtensions(tx *gorm.DB, data extensionSnapshot) error {
	for _, model := range []any{&models.ServerPluginAssociation{}, &models.ServerPlugin{}} {
		if err := tx.Where("1 = 1").Delete(model).Error; err != nil {
			return err
		}
	}
	return insertRows(tx, data.Plugins, data.Associations)
}
