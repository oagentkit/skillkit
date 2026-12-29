package disclose

// 2026-12-29 审计回归（skillkit#212）：New 的重名校验必须与点名/Exclude 同一
// 归一化口径（normalizeSkillName：TrimSpace + 小写）。此前唯一性按原值字节比较，
// 「Vue」与「vue」可同时入目录：点名返回两条同分（1000）技能，Exclude 一条连带
// 排掉另一条。

import (
	"strings"
	"testing"
)

// TestNewRejectsNormalizedNameDuplicate_Issue212 大小写/首尾空格变体重名必须在
// 加载期被拒，报错点名两侧原写法。
func TestNewRejectsNormalizedNameDuplicate_Issue212(t *testing.T) {
	cases := []struct {
		name string
		a, b string
	}{
		{"大小写变体", "Vue", "vue"},
		{"全大写变体", "Vue", "VUE"},
		{"首尾空格 + 小写变体", "Vue", "  vue  "},
		{"非 ASCII 大小写变体", "RAG 检索", "rag 检索"},
		{"精确重名（既有行为）", "alpha", "alpha"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New([]Skill{
				{Name: tc.a, Description: "a"},
				{Name: tc.b, Description: "b"},
			})
			if err == nil {
				t.Fatalf("同名变体 %q 与 %q 必须被 New 拒绝（点名会指到两个技能）", tc.a, tc.b)
			}
			if !strings.Contains(err.Error(), strings.TrimSpace(tc.a)) || !strings.Contains(err.Error(), strings.TrimSpace(tc.b)) {
				t.Fatalf("报错应点名两侧原写法 %q / %q，实得: %v", tc.a, tc.b, err)
			}
			if !strings.Contains(err.Error(), "重复") {
				t.Fatalf("报错应说明是重名（既有判据），实得: %v", err)
			}
		})
	}
}

// TestNewAcceptsDistinctNormalizedNames_Issue212 归一后不同的名字必须照常入目录：
// 重名校验不得误伤（例如前缀相同但不同名）。
func TestNewAcceptsDistinctNormalizedNames_Issue212(t *testing.T) {
	c, err := New([]Skill{
		{Name: "Vue", Description: "a"},
		{Name: "vuex", Description: "b"},
		{Name: "vue-router", Description: "c"},
	})
	if err != nil {
		t.Fatalf("归一后不同的名字不该被拒: %v", err)
	}
	res, err := c.Disclose(Query{Mention: "vue"}, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Scored) == 0 || res.Scored[0].Skill.Name != "Vue" || res.Scored[0].Score != scoreMention {
		t.Fatalf("点名 vue 应让 Vue 以点名分居首，实得 %+v", res.Scored)
	}
	for _, sc := range res.Scored[1:] {
		if sc.Score >= scoreMention {
			t.Fatalf("点名分只应有一条（归一后同名已被 New 拒绝），实得 %+v", res.Scored)
		}
	}
}

// TestNewRejectsVariantThenNoSplitScore_Issue212 反证：旧实现下 Vue/vue 能同时入目录
// 且点名返回两条同分。新实现应让构造直接失败，不再有「两条同分」的目录态。
func TestNewCatalogHasNoCaseVariantDup_Issue212(t *testing.T) {
	c, err := New([]Skill{{Name: "Vue", Description: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	// byName 键与 normalizeSkillName 同源：大小写变体查询也能直接定位同一成员。
	if _, ok := c.byName[normalizeSkillName("VUE")]; !ok {
		t.Fatalf("byName 键应为归一化名，实得键集 %v", c.byName)
	}
}
