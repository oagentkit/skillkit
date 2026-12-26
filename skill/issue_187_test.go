package skill

// 2026-12-26 审计回归（skillkit#187）：LibMeta.Validate 校验 eino frontmatter
// 扩展键 Context/Agent——非法 context 在加载期点名 skill 与字段报错，不静默
// 退回 inline；fork 类 context 必须带 agent。

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestLibMetaValidateContextAndAgent_Issue187(t *testing.T) {
	ok := []struct {
		name    string
		ctx     string
		agent   string
		wantCtx string
	}{
		{"inline-default", "", "", ""},
		{"fork-with-agent", "fork", "worker", "fork"},
		{"fork-with-context", "fork_with_context", "worker", "fork_with_context"},
	}
	for _, tc := range ok {
		md := "---\nname: Skill " + tc.name + "\ndescription: d\nversion: 1.0.0\n"
		if tc.ctx != "" {
			md += "context: " + tc.ctx + "\n"
		}
		if tc.agent != "" {
			md += "agent: " + tc.agent + "\n"
		}
		md += "---\nbody\n"
		fsys := fstest.MapFS{"_shared/skills/s/" + "SKILL.md": {Data: []byte(md)}}
		lib, err := LoadFromFS(fsys)
		if err != nil {
			t.Fatalf("%s: 合法元数据被拒: %v", tc.name, err)
		}
		if got := lib.Describe("s").Context; got != tc.wantCtx {
			t.Fatalf("%s: Context=%q want %q", tc.name, got, tc.wantCtx)
		}
	}

	bad := []struct {
		name    string
		ctx     string
		agent   string
		errSubs []string
	}{
		{"typo-forkk", "forkk", "", []string{"context", "forkk", "_shared/skills/bad/SKILL.md"}},
		{"typo-inline", "inline", "", []string{"context", "inline"}},
		{"case-sensitive", "FORK", "worker", []string{"context", "FORK"}},
		{"fork-missing-agent", "fork", "", []string{"context=fork", "agent"}},
		{"fork-with-context-missing-agent", "fork_with_context", "   ", []string{"context=fork_with_context", "agent"}},
	}
	for _, tc := range bad {
		md := "---\nname: Bad\ndescription: bad\nversion: 1.0.0\ncontext: " + tc.ctx + "\n"
		if tc.agent != "" {
			md += "agent: \"" + tc.agent + "\"\n"
		}
		md += "---\nbody\n"
		fsys := fstest.MapFS{"_shared/skills/bad/SKILL.md": {Data: []byte(md)}}
		_, err := LoadFromFS(fsys)
		if err == nil {
			t.Fatalf("%s: 非法元数据应加载失败", tc.name)
		}
		for _, sub := range tc.errSubs {
			if !strings.Contains(err.Error(), sub) {
				t.Fatalf("%s: 错误缺定位 %q: %v", tc.name, sub, err)
			}
		}
	}
}
