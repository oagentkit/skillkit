package skill

import (
	"context"
	"testing"
	"testing/fstest"

	adkskill "github.com/cloudwego/eino/adk/middlewares/skill"
)

func testADKLibrary(t *testing.T) *Library {
	t.Helper()
	fsys := fstest.MapFS{
		"_shared/skills/alpha/SKILL.md": {Data: []byte("---\nname: Alpha Title\ndescription: alpha desc\nversion: 1.0.0\ncontext: fork\nagent: worker\nmodel: gpt-x\n---\n# alpha body\nuse alpha")},
		"_shared/skills/beta/SKILL.md":  {Data: []byte("---\nname: beta\ndescription: beta desc\nversion: 0.1.0\n---\n# beta body")},
	}
	lib, err := LoadFromFS(fsys)
	if err != nil {
		t.Fatalf("LoadFromFS: %v", err)
	}
	return lib
}

func TestADKBackend_ListAndGet(t *testing.T) {
	lib := testADKLibrary(t)
	b := NewADKBackend(lib)

	fms, err := b.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(fms) != 2 || fms[0].Name != "alpha" || fms[1].Name != "beta" {
		t.Fatalf("List 清单不符（应字典序 alpha/beta）：%+v", fms)
	}
	if fms[0].Description != "alpha desc" || fms[0].Context != adkskill.ContextModeFork || fms[0].Agent != "worker" || fms[0].Model != "gpt-x" {
		t.Fatalf("FrontMatter 映射不符：%+v", fms[0])
	}

	sk, err := b.Get(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if sk.Name != "alpha" || sk.Description != "alpha desc" || sk.Context != adkskill.ContextModeFork || sk.Model != "gpt-x" {
		t.Fatalf("Get FrontMatter 不符：%+v", sk.FrontMatter)
	}
	if sk.Content != "# alpha body\nuse alpha" {
		t.Fatalf("Get 正文应剥 frontmatter，实际 %q", sk.Content)
	}

	// 展示名别名归一：Get("Alpha Title") → 规范名 alpha
	sk2, err := b.Get(context.Background(), "Alpha Title")
	if err != nil || sk2.Name != "alpha" {
		t.Fatalf("别名归一失败：%+v err=%v", sk2.FrontMatter, err)
	}
	if _, err := b.Get(context.Background(), "missing"); err == nil {
		t.Fatal("不存在的技能应报错")
	}
}

func TestADKBackend_NilLibrary(t *testing.T) {
	b := NewADKBackend(nil)
	if _, err := b.List(context.Background()); err == nil {
		t.Fatal("nil Library List 应报未装配")
	}
	if _, err := b.Get(context.Background(), "x"); err == nil {
		t.Fatal("nil Library Get 应报未装配")
	}
}
