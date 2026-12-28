package disclose

import (
	"strings"
	"testing"
)

// Skill.Resources 的三种显式声明形态与 glob 拒绝（skillkit#207）。
//
// 失效形态：字段文档曾以 "**/*.vue" 为示例，而 resourceHitLower 不做 glob，
// 该形态按字面路径段匹配、任何真实路径都不命中——宿主照文档登记时技能的资源
// 披露通道静默死亡（无错误、无告警）。本文件钉住：含 "*"/"?" 的声明在 New
// 加载期 fail-fast；三种合法形态照常命中。
func TestNewRejectsGlobResource(t *testing.T) {
	for _, decl := range []string{"**/*.vue", "*.go", "src/?.go", "deploy/*", "**"} {
		c, err := New([]Skill{{Name: "s", Description: "d", Resources: []string{decl}}})
		if err == nil {
			t.Fatalf("资源项 %q 含 glob 字符应在加载期报错，得到目录 %v", decl, c != nil)
		}
		if !strings.Contains(err.Error(), "glob") {
			t.Fatalf("报错应指向 glob 形态: %v", err)
		}
		if c != nil {
			t.Fatalf("报错时不应返回目录: %v", c)
		}
	}
}

func TestNewAcceptsDeclaredResourceForms(t *testing.T) {
	for _, decl := range []string{".vue", "deploy/", "src/logs", "log"} {
		if _, err := New([]Skill{{Name: "s", Description: "d", Resources: []string{decl}}}); err != nil {
			t.Fatalf("合法声明 %q 被拒绝: %v", decl, err)
		}
	}
	// 后缀形态仍命中真实路径（与文档一致）。
	c, err := New([]Skill{{Name: "vue", Description: "vue 组件开发工作流", Resources: []string{".vue"}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Disclose(Query{Resources: []string{"src/components/App.vue"}}, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skills) != 1 || res.Skills[0].Name != "vue" {
		t.Fatalf("后缀声明应命中真实路径: %+v", res)
	}
}
