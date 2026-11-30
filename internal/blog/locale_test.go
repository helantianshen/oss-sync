package blog

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestShareTemplatesFollowRequestLanguage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h, err := New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, accept, query string
		want, notWant       []string
	}{
		{"default stays Chinese", "", "", []string{`lang="zh-CN"`, "分享阅读", "返回顶部"}, []string{"Back to top"}},
		{"English browser", "en-US,en;q=0.9", "", []string{`lang="en"`, "Shared note", "Back to top", "Contents"}, []string{"分享阅读", "返回顶部", "目录"}},
		{"unsupported browser language", "sk-SK,sk", "", []string{"分享阅读"}, nil},
		{"explicit query wins", "zh-CN", "?lang=en", []string{"Shared note"}, []string{"分享阅读"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/p/x"+tc.query, nil)
			if tc.accept != "" {
				c.Request.Header.Set("Accept-Language", tc.accept)
			}
			h.renderTemplate(c, renderParams{ThemeName: "default", Title: "t", ArticleTitle: "t", ContentHTML: "<h2>a</h2>"})
			body := w.Body.String()
			for _, s := range tc.want {
				if !strings.Contains(body, s) {
					t.Errorf("missing %q", s)
				}
			}
			for _, s := range tc.notWant {
				if strings.Contains(body, s) {
					t.Errorf("unexpected %q", s)
				}
			}
			if got := w.Header().Get("Vary"); !strings.Contains(got, "Accept-Language") {
				t.Errorf("Vary = %q", got)
			}
		})
	}
}

func TestRemovedPageFollowsRequestLanguage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h, err := New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/p/x", nil)
	c.Request.Header.Set("Accept-Language", "en")
	h.renderRemoved(c)
	if body := w.Body.String(); !strings.Contains(body, "Content removed") || strings.Contains(body, "内容已移除") {
		t.Errorf("removed page not English: %s", body)
	}
}
