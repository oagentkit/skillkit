package disclose

// 2026-12-26 审计回归（skillkit#190）：点名精确命中按大小写无关口径比较
// （与 normalizeSkillName/Exclude/名称包含同一套），大小写变体点名仍拿
// 1000 点名分并压过任何相关度信号。

import "testing"

func TestMentionCaseInsensitive_Issue190(t *testing.T) {
	cat, err := New([]Skill{
		{Name: "Vue", Description: "组件开发规范（描述与查询词无交集）", Resources: []string{".vue"}},
		{Name: "vuex", Description: "vue vuex state 三个查询词全写进描述"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, mention := range []string{"Vue", "vue", "VUE", "vUe", "  VUE  "} {
		res, err := cat.Disclose(Query{Mention: mention, Text: "vue vuex state"}, Budget{})
		if err != nil {
			t.Fatalf("Disclose(%q): %v", mention, err)
		}
		if len(res.Skills) == 0 || res.Skills[0].Name != "Vue" {
			t.Fatalf("mention=%q 未让点名技能 Vue 胜出: %+v", mention, res.Scored)
		}
		if res.Scored[0].Score != scoreMention {
			t.Fatalf("mention=%q Vue 分=%d want %d", mention, res.Scored[0].Score, scoreMention)
		}
		if res.Scored[1].Skill.Name != "vuex" || res.Scored[1].Score >= scoreMention {
			t.Fatalf("mention=%q vuex 应落相关度档并低于点名分: %+v", mention, res.Scored)
		}
	}
}

func TestMentionCaseInsensitiveTable_Issue190(t *testing.T) {
	cases := []struct {
		skillName string
		mention   string
	}{
		{"Vue", "VUE"},
		{"MySkill", "myskill"},
		{"RAG 检索", "rag 检索"},
		{"技能A", "技能A"},
	}
	for _, tc := range cases {
		cat, err := New([]Skill{{Name: tc.skillName, Description: "d"}})
		if err != nil {
			t.Fatal(err)
		}
		res, err := cat.Disclose(Query{Mention: tc.mention}, Budget{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Scored) != 1 || res.Scored[0].Score != scoreMention {
			t.Fatalf("点名 %q 命中技能 %q 应得 %d 分，实得 %+v", tc.mention, tc.skillName, scoreMention, res.Scored)
		}
	}
}
