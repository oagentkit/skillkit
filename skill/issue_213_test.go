package skill

// 2026-12-29 审计回归（skillkit#213）：WithContentCap / capContent 声明的
// 「单次返回全文上限（字节）」必须对**最终输出**成立——含尾部截断声明。
// 此前先按 cap 截正文再拼约 146 字节声明，总长恒超 cap（cap=50 输出 196 字节）。
// 口径与 RenderList 的 #126 同款：任何分支都不输出超预算字节。

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cloudwego/eino/components/tool"
)

// 期望的声明文本（与实现同源；独立写成字面量以便旧实现也能编译、暴露行为 FAIL）。
const (
	issue213FullNote = "\n\n[系统提示] 技能全文超过上限已截断；以上为前缀内容，请基于已有信息继续，必要时申请平台侧拆分技能。"
	issue213MinNote  = "…（技能全文超上限已截断）"
)

// TestCapContentNeverExceedsCap_Issue213 cap=N 时 len(Content) 必须 <= N，
// 且保留截断语义（尾声明 / 最小声明省略标记）、rune 对齐、Checksum 重算。
func TestCapContentNeverExceedsCap_Issue213(t *testing.T) {
	bigASCII := strings.Repeat("A", 5000)
	bigCJK := strings.Repeat("技", 600) // 1800 字节（多字节正文）
	noteLen := len(issue213FullNote)
	minLen := len(issue213MinNote)

	cases := []struct {
		name    string
		content string
		cap     int
	}{
		{"极小预算1", bigASCII, 1},
		{"极小预算2", bigASCII, 2},
		{"极小预算3（省略标记刚好装下）", bigASCII, 3},
		{"极小预算10", bigASCII, 10},
		{"极小预算39（最小声明刚好装下）", bigASCII, minLen},
		{"极小预算50（issue 复现值）", bigASCII, 50},
		{"小于完整声明1字节", bigASCII, noteLen - 1},
		{"等于完整声明（无正文余量）", bigASCII, noteLen},
		{"完整声明+1字节正文", bigASCII, noteLen + 1},
		{"预算500", bigASCII, 500},
		{"预算1000（公开入口复现值）", bigASCII, 1000},
		{"多字节正文+预算500", bigCJK, 500},
		{"多字节正文+极小预算40", bigCJK, 40},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := &useSkillOut{Content: tc.content, Checksum: contentChecksum(tc.content)}
			capContent(out, tc.cap)
			if len(out.Content) > tc.cap {
				t.Fatalf("cap=%d 输出超预算（skillkit#213）: len=%d\n%q", tc.cap, len(out.Content), out.Content)
			}
			if !utf8.ValidString(out.Content) {
				t.Fatalf("cap=%d 输出含非法 UTF-8", tc.cap)
			}
			if out.Content == tc.content {
				t.Fatalf("cap=%d 全文超限必须截断（不得原样返回）", tc.cap)
			}
			if out.Checksum != contentChecksum(out.Content) {
				t.Fatalf("cap=%d Checksum 应对截断产物重算: %q != %q", tc.cap, out.Checksum, contentChecksum(out.Content))
			}
			firstRune := string([]rune(tc.content)[0:1])
			switch {
			case tc.cap >= noteLen:
				// 完整声明装得下：尾声明 + 余量给正文前缀（cap==noteLen 时无余量）。
				if !strings.HasSuffix(out.Content, issue213FullNote) {
					t.Fatalf("cap=%d 预算够时须以完整截断声明收尾: %q", tc.cap, out.Content)
				}
				if tc.cap >= noteLen+3 && !strings.HasPrefix(out.Content, firstRune) {
					t.Fatalf("cap=%d 截断产物应保留正文前缀: %q", tc.cap, out.Content)
				}
			case tc.cap >= minLen:
				// 完整声明装不下：退化为最小声明（含省略标记 "…"），余量仍给正文前缀。
				if !strings.HasSuffix(out.Content, issue213MinNote) {
					t.Fatalf("cap=%d 应退化为最小声明 %q 收尾，实得 %q", tc.cap, issue213MinNote, out.Content)
				}
				if tc.cap >= minLen+3 && !strings.HasPrefix(out.Content, firstRune) {
					t.Fatalf("cap=%d 退化形态应保留正文前缀: %q", tc.cap, out.Content)
				}
			case tc.cap >= 3:
				// 连最小声明都装不下：输出为最小声明的 rune 对齐前缀，且省略标记 "…" 仍在。
				if !strings.HasPrefix(issue213MinNote, out.Content) || !strings.HasPrefix(out.Content, "…") {
					t.Fatalf("cap=%d 截断产物应为最小声明的 rune 对齐前缀且保留省略标记: %q", tc.cap, out.Content)
				}
			default:
				// cap<3 连 "…"（3 字节）都放不下：只能为空串，且不得超预算。
				if out.Content != "" {
					t.Fatalf("cap=%d 连省略标记都放不下时应为空串，实得 %q", tc.cap, out.Content)
				}
			}
		})
	}
}

// TestCapContentBoundary_Issue213 边界值：正文刚好不超不截、超 1 字节必截且不超 cap。
func TestCapContentBoundary_Issue213(t *testing.T) {
	body := strings.Repeat("B", 100)
	cases := []struct {
		name        string
		cap         int
		wantChanged bool
	}{
		{"正文刚好等于上限", 100, false},
		{"正文小于上限1字节", 101, false},
		{"正文超上限1字节", 99, true},
		{"正文超上限很多", 50, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := &useSkillOut{Content: body, Checksum: contentChecksum(body)}
			capContent(out, tc.cap)
			if len(out.Content) > tc.cap {
				t.Fatalf("cap=%d 输出超预算: %d 字节", tc.cap, len(out.Content))
			}
			if !tc.wantChanged {
				if out.Content != body || out.Checksum != contentChecksum(body) {
					t.Fatalf("cap=%d 正文不超上限时必须原样返回，实得 len=%d", tc.cap, len(out.Content))
				}
				return
			}
			if out.Content == body {
				t.Fatalf("cap=%d 正文超上限必须截断", tc.cap)
			}
			if out.Checksum != contentChecksum(out.Content) {
				t.Fatalf("cap=%d 截断后 Checksum 必须绑定返回产物", tc.cap)
			}
			if !strings.Contains(out.Content, "已截断") {
				t.Fatalf("cap=%d 截断产物须带截断语义（声明或最小声明）: %q", tc.cap, out.Content)
			}
		})
	}
	// cap<=0 不限：原样返回、不重算。
	out := &useSkillOut{Content: body, Checksum: contentChecksum(body)}
	capContent(out, 0)
	if out.Content != body {
		t.Fatal("cap<=0 应不限且原样")
	}
}

// TestAsSkillToolContentCapHonored_Issue213 公开入口：WithContentCap(1000) 对
// 5000 字节技能的输出总字节必须 <= 1000。
func TestAsSkillToolContentCapHonored_Issue213(t *testing.T) {
	dir := t.TempDir()
	body := "# 大技能\n\n" + strings.Repeat("A", 5000)
	writeSkillFile(t, dir, "big", body)
	p := NewFileProvider(dir)
	bt, err := AsSkillTool(p, []string{"big"}, WithContentCap(1000))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := bt.(tool.InvokableTool).InvokableRun(context.Background(), `{"name":"big"}`)
	if err != nil {
		t.Fatal(err)
	}
	var out useSkillOut
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("出参非 JSON: %v", err)
	}
	if len(out.Content) > 1000 {
		t.Fatalf("WithContentCap(1000) 输出总字节必须 <= 1000，实得 %d", len(out.Content))
	}
	if !strings.Contains(out.Content, "已截断") {
		t.Fatalf("输出应保留截断声明: %q", out.Content[max(0, len(out.Content)-60):])
	}
	if out.Checksum != contentChecksum(out.Content) {
		t.Fatal("截断后 Checksum 必须绑定实际返回的 Content")
	}
}
