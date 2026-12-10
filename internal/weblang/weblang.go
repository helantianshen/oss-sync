// Package weblang 解析网页请求的界面语言，供控制台与公开分享页共用
package weblang

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// Cookie 保存用户手动选择的网页语言
const Cookie = "oss_web_language"

// Requested 按 ?lang、语言 Cookie、Accept-Language 的顺序返回 "zh" 或 "en"；都未命中时返回空串
func Requested(c *gin.Context) string {
	cookie, _ := c.Cookie(Cookie)
	for _, candidate := range []string{c.Query("lang"), cookie} {
		if candidate == "zh" || candidate == "en" {
			return candidate
		}
	}
	accept := c.GetHeader("Accept-Language")
	if accept == "" {
		return ""
	}
	// 遍历所有语言段，按 q 值选择客户端偏好最高的支持语言
	// q=0 表示客户端明确不接受该语言，必须排除
	bestLang := ""
	bestQ := -1.0
	for _, part := range strings.Split(accept, ",") {
		piece := strings.TrimSpace(part)
		q := 1.0
		if idx := strings.Index(piece, ";"); idx >= 0 {
			params := piece[idx+1:]
			piece = piece[:idx]
			if qi := strings.Index(params, "q="); qi >= 0 {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(params[qi+2:]), 64); err == nil {
					q = parsed
				}
			}
		}
		tag := strings.TrimSpace(piece)
		// 取主语言子标签：zh-CN -> zh, en-US -> en
		if idx := strings.Index(tag, "-"); idx > 0 {
			tag = tag[:idx]
		}
		tag = strings.ToLower(tag)
		if tag != "zh" && tag != "en" {
			continue
		}
		if q > bestQ {
			bestLang = tag
			bestQ = q
		}
	}
	if bestQ <= 0 {
		return ""
	}
	return bestLang
}
