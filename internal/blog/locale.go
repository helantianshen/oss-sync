package blog

import (
	"github.com/gin-gonic/gin"

	"github.com/helantianshen/oss-sync/internal/weblang"
)

// shareText 保存公开分享页的界面文案，值为 [中文, 英文]
var shareText = map[string][2]string{
	"skip_to_article":   {"跳到文章正文", "Skip to article"},
	"shared_reading":    {"分享阅读", "Shared note"},
	"reading_tools":     {"阅读工具", "Reading tools"},
	"theme_mode":        {"主题模式", "Theme"},
	"theme_auto":        {"自动", "Auto"},
	"theme_light":       {"亮色", "Light"},
	"theme_dark":        {"暗色", "Dark"},
	"copy_article":      {"一键复制", "Copy article"},
	"back_to_top":       {"返回顶部", "Back to top"},
	"custom_header":     {"自定义页眉", "Custom header"},
	"custom_footer":     {"自定义页脚", "Custom footer"},
	"article_toc":       {"文章目录", "Contents"},
	"open_toc":          {"展开目录", "Open contents"},
	"close_toc":         {"关闭目录", "Close contents"},
	"toc":               {"目录", "Contents"},
	"close":             {"关闭", "Close"},
	"file_tree":         {"文件目录", "Files"},
	"removed_title":     {"内容已移除", "Content removed"},
	"removed_heading":   {"此内容已被作者移除或重命名", "This content was removed or renamed by its author"},
	"removed_missing":   {"原分享链接对应的文章不存在或已被发布者删除。", "The note behind this link no longer exists or was deleted by its publisher."},
	"removed_rebind":    {"若您是发布者，请先同步文章，再在 Obsidian 的 OSS Sync 分享管理中选择「重新绑定文章」，即可继续使用原链接。", "If you published it, sync the note, then choose \"Rebind note\" in OSS Sync share management in Obsidian to keep using this link."},
	"password_required": {"需要密码", "Password required"},
	"password_label":    {"密码：", "Password: "},
	"password_submit":   {"访问", "Open"},
}

// pageLang 返回公开页面语言：显式选择或浏览器偏好优先，否则保持中文
func pageLang(c *gin.Context) string {
	if lang := weblang.Requested(c); lang != "" {
		return lang
	}
	return "zh"
}

// shareT 按语言返回文案，未知键原样返回
func shareT(lang, key string) string {
	entry, ok := shareText[key]
	if !ok {
		return key
	}
	if lang == "en" {
		return entry[1]
	}
	return entry[0]
}

// htmlLang 把内部语言标识映射为 HTML lang 属性值
func htmlLang(lang string) string {
	if lang == "en" {
		return "en"
	}
	return "zh-CN"
}
