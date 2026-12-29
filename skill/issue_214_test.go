package skill

// 2026-12-29 审计回归（skillkit#214）：ListSkills 的候选筛选必须区分「非技能
// 条目」与「损坏技能」。
//
// 技能布局约定（与 Library.loadEntry 同源）：
//   - 目录形态 root/<name>/SKILL.md：目录下存在 SKILL.md 才算技能候选；
//     无 SKILL.md 的第一层目录（.git / assets / _shared 等）是非技能内容，静默跳过；
//   - 文件形态 root/<name>.md：第一层 *.md 是单文件技能；但 README.md / AGENTS.md
//     这类通用说明文档不是技能（不进清单、不触发 OnCorrupt）；
//   - 候选条目 Resolve 失败（如 SKILL.md 读不了）才是真损坏，仍经 OnCorrupt 留痕。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestListSkillsSkipsNonSkillEntries_Issue214 issue 复现场景：根目录含
// alpha/SKILL.md + .git/ + assets/ + _shared/ + README.md，清单只应有 alpha，
// OnCorrupt 零调用。
func TestListSkillsSkipsNonSkillEntries_Issue214(t *testing.T) {
	root := t.TempDir()
	writeSkillFile(t, root, "alpha", "---\nname: Alpha 展示名\ndescription: 一个小技能\n---\n\n正文\n")
	for _, d := range []string{".git", "assets", "_shared", "node_modules"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 非 .md 文件也不是技能
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 根目录说明文档不是技能
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# 说明\n\n这不是技能。\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fp := NewFileProvider(root)
	var corrupted []string
	fp.OnCorrupt = func(name string, err error) { corrupted = append(corrupted, name+": "+err.Error()) }

	metas, err := fp.ListSkills(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 1 || metas[0].Name != "alpha" {
		t.Fatalf("清单只应有 alpha（skillkit#214），实得 %+v", metas)
	}
	if metas[0].Title != "Alpha 展示名" {
		t.Fatalf("alpha 元数据不符: %+v", metas[0])
	}
	if len(corrupted) != 0 {
		t.Fatalf("非技能目录/说明文档不得触发 OnCorrupt（skillkit#214），实得 %v", corrupted)
	}
}

// TestListSkillsSkipsDocMarkdown_Issue214 通用说明文档文件名不得被登记成技能；
// 真正的单文件技能（含无 frontmatter 的既有约定）照常发现。
func TestListSkillsSkipsDocMarkdown_Issue214(t *testing.T) {
	docNames := []string{
		"README.md", "readme.md", "Readme.md",
		"AGENTS.md", "CLAUDE.md", "CHANGELOG.md", "CONTRIBUTING.md",
		"LICENSE.md", "NOTICE.md", "SECURITY.md", "CODE_OF_CONDUCT.md",
	}
	for _, docName := range docNames {
		t.Run(docName, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, docName), []byte("# 文档\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeSkillFile(t, root, "alpha", "---\nname: alpha\ndescription: d\n---\n\n正文\n")
			// 无 frontmatter 的裸 .md 是既有单文件技能形态，必须保留
			if err := os.WriteFile(filepath.Join(root, "plain.md"), []byte("# 无元数据\n\n正文。\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			fp := NewFileProvider(root)
			var corrupted []string
			fp.OnCorrupt = func(name string, err error) { corrupted = append(corrupted, name) }

			metas, err := fp.ListSkills(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			for _, m := range metas {
				got[m.Name] = true
			}
			if got[strings.TrimSuffix(docName, ".md")] {
				t.Fatalf("说明文档 %s 不得登记成技能条目（skillkit#214），实得 %+v", docName, metas)
			}
			if !got["alpha"] || !got["plain"] {
				t.Fatalf("真技能（目录形态 + 裸 .md 形态）必须照常发现，实得 %+v", metas)
			}
			if len(metas) != 2 {
				t.Fatalf("清单应恰有 alpha/plain 两条，实得 %+v", metas)
			}
			if len(corrupted) != 0 {
				t.Fatalf("说明文档不得触发 OnCorrupt，实得 %v", corrupted)
			}
		})
	}
}

// TestListSkillsRealCorruptStillReported_Issue214 真损坏的技能仍必须触发
// OnCorrupt（不得把真错误一并吞掉）：finite/ 的 SKILL.md 读不了（EISDIR），
// 而同目录下的非技能目录 assets/ 静默跳过。
func TestListSkillsRealCorruptStillReported_Issue214(t *testing.T) {
	root := t.TempDir()
	writeSkillFile(t, root, "good", "---\nname: good\ndescription: d\n---\n\n正文\n")
	// broken/SKILL.md 是目录：stat 成功、读取报 EISDIR → 候选条目解析失败（真损坏）
	if err := os.MkdirAll(filepath.Join(root, "broken", "SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 非技能目录：无 SKILL.md
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}

	fp := NewFileProvider(root)
	var corrupted []string
	fp.OnCorrupt = func(name string, err error) { corrupted = append(corrupted, name) }

	metas, err := fp.ListSkills(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 1 || metas[0].Name != "good" {
		t.Fatalf("完好技能应照常列出: %+v", metas)
	}
	if len(corrupted) != 1 || corrupted[0] != "broken" {
		t.Fatalf("真损坏技能必须经 OnCorrupt 留痕且只报 broken（skillkit#214），实得 %v", corrupted)
	}
}
