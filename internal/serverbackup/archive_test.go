package serverbackup_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/helantianshen/oss-sync/internal/config"
	"github.com/helantianshen/oss-sync/internal/database"
	"github.com/helantianshen/oss-sync/internal/history"
	"github.com/helantianshen/oss-sync/internal/models"
	"github.com/helantianshen/oss-sync/internal/reconcile"
	"github.com/helantianshen/oss-sync/internal/recycle"
	"github.com/helantianshen/oss-sync/internal/serverbackup"
)

func TestRecycleAndHistorySurviveReconcileAndArchiveRestore(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		Database: config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(dir, "test.db")},
		Storage:  config.StorageConfig{DataDir: dir},
	}
	db, err := database.Init(cfg)
	must(t, err)
	conn, err := db.DB()
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	must(t, database.AutoMigrate(db))

	user := models.User{Username: "archive-test", Role: "admin", PasswordHash: "fixture"}
	must(t, db.Create(&user).Error)
	vault := models.Vault{ID: uuid.NewString(), OwnerID: user.ID, Name: "Archive test"}
	must(t, db.Create(&vault).Error)
	content := []byte("deleted markdown")
	file := models.File{
		UserID: user.ID, VaultID: vault.ID, Path: "note.md", Type: "markdown",
		Size: int64(len(content)), Hash: fmt.Sprintf("%x", sha256.Sum256(content)),
		Revision: 10, IsDeleted: true, DeletedAt: sql.NullTime{Time: time.Now(), Valid: true},
	}
	must(t, db.Create(&file).Error)
	file.StorageKey = recycle.Key(vault.ID, file.ID)
	must(t, db.Save(&file).Error)
	recycled := recycle.DiskPath(dir, file)
	must(t, os.MkdirAll(filepath.Dir(recycled), 0o750))
	must(t, os.WriteFile(recycled, content, 0o600))
	key, hash, size, err := history.StoreSnapshot(dir, vault.ID, recycled)
	must(t, err)
	row := models.FileHistory{
		VaultID: vault.ID, FilePath: file.Path, Action: history.ActionDelete,
		Revision: file.Revision, ContentKey: key, Hash: hash, Size: size,
	}
	must(t, db.Create(&row).Error)
	_, err = reconcile.New(db, cfg).Run(true)
	must(t, err)

	manager := serverbackup.New(db, dir, 0)
	archive, err := manager.Create(context.Background(), serverbackup.Full)
	must(t, err)
	if archive.Missing != 0 {
		t.Fatalf("reconciliation removed %d referenced payloads", archive.Missing)
	}
	must(t, os.Remove(recycled))
	must(t, manager.Restore(context.Background(), archive.ID))
	_, err = reconcile.New(db, cfg).Run(true)
	must(t, err)

	var restored models.File
	must(t, db.First(&restored, file.ID).Error)
	body, err := os.ReadFile(recycle.DiskPath(dir, restored))
	must(t, err)
	if !restored.IsDeleted || restored.Revision <= file.Revision || string(body) != string(content) {
		t.Fatalf("recycle entry was not restored: %+v", restored)
	}
	must(t, db.First(&row, row.ID).Error)
	body, err = history.ReadSnapshot(dir, row.ContentKey)
	must(t, err)
	if string(body) != string(content) {
		t.Fatalf("restored history content: %q", body)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestFullBackupRestoresExtensionsAndThemeSettingsOnAnotherServer(t *testing.T) {
	ctx := context.Background()
	sourceDB, sourceDir := extensionTestServer(t, "source")
	targetDB, targetDir := extensionTestServer(t, "target")
	var sourceUser models.User
	must(t, sourceDB.Where("username = ?", "source").First(&sourceUser).Error)
	vault := models.Vault{ID: uuid.NewString(), OwnerID: sourceUser.ID, Name: "Theme vault"}
	must(t, sourceDB.Create(&vault).Error)
	plugin := models.ServerPlugin{ID: "example", Name: "Example", Runtime: "wasm", Version: "1.0.0", Enabled: true}
	must(t, sourceDB.Create(&plugin).Error)
	must(t, sourceDB.Create(&models.ServerPluginAssociation{
		PluginID: plugin.ID, Kind: "blog_theme", TargetID: "example-blog", TargetName: "Example blog",
	}).Error)
	must(t, sourceDB.Create(&models.VaultSetting{
		VaultID: vault.ID, ThemeName: "example-blog", ThemeConfig: models.JSONMap{"accent": "#123456"},
	}).Error)
	must(t, sourceDB.Create(&models.UserSetting{
		UserID: sourceUser.ID, ConsoleThemeName: "example-console",
	}).Error)
	must(t, sourceDB.Create(&models.VaultPluginSetting{
		VaultID: vault.ID, PluginID: plugin.ID, Config: models.JSONMap{"blog_name": "Restored title"},
	}).Error)
	files := map[string]string{
		"plugins/example/manifest.json":                 `{"id":"example"}`,
		"plugins/example/plugin.wasm":                   "wasm-payload",
		"themes/example-blog/style.css":                 "body { color: red; }",
		"themes/example-blog/.oss-plugin-resource.json": `{"plugin_id":"example"}`,
		"console-themes/example-console/theme.css":      "body { color: blue; }",
	}
	for name, content := range files {
		writeExtensionFixture(t, sourceDir, name, content)
	}
	writeExtensionFixture(t, targetDir, "plugins/old/manifest.json", "old package")
	// A bad target path forces the swap to fail after moving the plugins root.
	writeExtensionFixture(t, targetDir, "themes", "old target file")
	source := serverbackup.New(sourceDB, sourceDir, 0)
	target := serverbackup.New(targetDB, targetDir, 0)
	full, err := source.Create(ctx, serverbackup.Full)
	must(t, err)
	archive, _, err := source.Open(full.ID)
	must(t, err)
	defer archive.Close()
	imported, err := target.Import(archive)
	must(t, err)
	if err := target.Restore(ctx, imported.ID); err == nil {
		t.Fatal("restore into a non-directory themes path unexpectedly succeeded")
	}
	old, err := os.ReadFile(filepath.Join(targetDir, "plugins", "old", "manifest.json"))
	must(t, err)
	if string(old) != "old package" {
		t.Fatal("rolling back a failed swap changed the target plugin")
	}
	var targetUser models.User
	must(t, targetDB.Where("username = ?", "target").First(&targetUser).Error)
	must(t, os.Remove(filepath.Join(targetDir, "themes")))
	runtime := &testExtensionRuntime{}
	target.SetExtensionRuntime(runtime)
	must(t, target.Restore(ctx, imported.ID))
	if !runtime.unloaded || !runtime.loaded {
		t.Fatal("plugin runtime was not reloaded during restore")
	}
	for name, content := range files {
		body, err := os.ReadFile(filepath.Join(targetDir, filepath.FromSlash(name)))
		must(t, err)
		if string(body) != content {
			t.Errorf("restored %s content = %q", name, body)
		}
	}
	var record models.ServerPlugin
	must(t, targetDB.First(&record, "id = ?", plugin.ID).Error)
	if !record.Enabled || record.Version != plugin.Version {
		t.Fatalf("restored plugin = %+v", record)
	}
	var association models.ServerPluginAssociation
	must(t, targetDB.First(&association, "plugin_id = ?", plugin.ID).Error)
	if association.TargetID != "example-blog" {
		t.Fatalf("restored association = %+v", association)
	}
	var theme models.VaultSetting
	must(t, targetDB.First(&theme, "vault_id = ?", vault.ID).Error)
	var prefs models.UserSetting
	must(t, targetDB.First(&prefs, "user_id = ?", sourceUser.ID).Error)
	var settings models.VaultPluginSetting
	must(t, targetDB.First(&settings, "vault_id = ? AND plugin_id = ?", vault.ID, plugin.ID).Error)
	if theme.ThemeName != "example-blog" || theme.ThemeConfig["accent"] != "#123456" ||
		prefs.ConsoleThemeName != "example-console" || settings.Config["blog_name"] != "Restored title" {
		t.Fatalf("restored settings: theme=%+v console=%+v plugin=%+v", theme, prefs, settings)
	}
}

func TestLegacyFullBackupLeavesExistingExtensionsInPlace(t *testing.T) {
	db, dir := extensionTestServer(t, "target")
	ctx := context.Background()
	plugin := models.ServerPlugin{ID: "existing", Name: "Existing", Version: "1.0.0"}
	must(t, db.Create(&plugin).Error)
	writeExtensionFixture(t, dir, "plugins/existing/manifest.json", "current package")
	header := serverbackup.Archive{Kind: serverbackup.Full, Format: 1, CreatedAt: time.Now().UTC()}
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for name, data := range map[string]any{
		"manifest.json": header,
		"snapshot.json": struct {
			serverbackup.Archive
			Users []models.User `json:"users"`
		}{header, []models.User{{ID: 1, Username: "original-admin", Role: "admin", PasswordHash: "fixture"}}},
	} {
		entry, err := writer.Create(name)
		must(t, err)
		must(t, json.NewEncoder(entry).Encode(data))
	}
	must(t, writer.Close())
	manager := serverbackup.New(db, dir, 0)
	archive, err := manager.Import(&buf)
	must(t, err)
	must(t, manager.Restore(ctx, archive.ID))
	var record models.ServerPlugin
	must(t, db.First(&record, "id = ?", plugin.ID).Error)
	body, err := os.ReadFile(filepath.Join(dir, "plugins", "existing", "manifest.json"))
	must(t, err)
	if string(body) != "current package" {
		t.Fatal("legacy archive replaced a plugin directory it did not contain")
	}
}

func extensionTestServer(t *testing.T, username string) (*gorm.DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := database.Init(&config.Config{Database: config.DatabaseConfig{
		Driver: "sqlite", DSN: filepath.Join(dir, "test.db"),
	}})
	must(t, err)
	conn, err := db.DB()
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	must(t, database.AutoMigrate(db))
	must(t, db.Create(&models.User{Username: username, Role: "admin", PasswordHash: "fixture"}).Error)
	return db, dir
}

func writeExtensionFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	target := filepath.Join(dir, filepath.FromSlash(name))
	must(t, os.MkdirAll(filepath.Dir(target), 0o750))
	must(t, os.WriteFile(target, []byte(content), 0o600))
}

type testExtensionRuntime struct {
	unloaded, loaded bool
}

func (r *testExtensionRuntime) Unload(context.Context) error {
	r.unloaded = true
	return nil
}

func (r *testExtensionRuntime) LoadEnabled(context.Context) error {
	if !r.unloaded {
		return fmt.Errorf("loading without unloading first")
	}
	r.loaded = true
	return nil
}
