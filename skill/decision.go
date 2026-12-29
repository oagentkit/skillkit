package skill

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"

	"github.com/oagentkit/guardx/fence"
	"github.com/oagentkit/textx/textutil"
)

// ---------- 决策使用：use_skill 工具（渐进披露） ----------

// 预算缺省（两级渐进披露的预算面，批次五十三自 bianque 沉淀）：
// 清单渲染超预算确定性降级；use_skill 全文超上限截断并声明。
// 调用方显式传值覆盖（0=回落缺省，负=不限的语义在 RenderList/Cap 侧）。
const (
	DefaultListBudget = 20_000  // RenderList 清单预算（字节）
	DefaultContentCap = 100_000 // use_skill 全文上限（字节）
)

// RenderList 清单渲染 + 确定性预算降级（对标 ZCode skills.ts 的预算-降级形态：
// 降级是确定性行为而非异常——超预算的形态可测试、可预期）。
//
// budget≤0 = 不限（等价 ListPrompt）；>0 = 预算字节。降级两级：
// 全额（名称+描述，ListPrompt 同款）→ 超预算降级为纯名单（name only）→
// 仍超则按预算截断 + 末尾注明。多字节字符按完整名回退，不截半个字。
func RenderList(metas []Meta, budget int) string {
	full := ListPrompt(metas)
	if budget <= 0 || len(full) <= budget {
		return full
	}
	names := make([]string, 0, len(metas))
	for _, m := range metas {
		names = append(names, listEntryName(m.Name))
	}
	degraded := "可用 skill 清单（清单超预算，已降级为纯名单；按名用 use_skill 加载，描述见技能库）：\n" +
		strings.Join(names, ", ")
	if len(degraded) > budget {
		joined := strings.Join(names, ", ")
		head := "可用 skill 清单（清单过长已截断）：\n"
		tail := " …（其余技能名见技能库）"
		// 头尾计入预算（此前重组后必然超预算，预算契约被软化）；正文按
		// TruncBytes rune 对齐截断（此前字节截断可切碎多字节技能名）
		bodyBudget := budget - len(head) - len(tail)
		if bodyBudget < 0 {
			// 预算连头尾声明都装不下（skillkit#126）：退化为最小声明并按
			// 预算截断。此前 clamp 到 0 仍拼 head+tail 原样返回，极小预算
			// 下输出恒超限——「>0 = 预算字节」的契约在此分支静默失守。
			minimal, _ := textutil.TruncBytes("可用 skill 清单过长，其余见技能库", budget)
			return minimal
		}
		truncated, _ := textutil.TruncBytes(joined, bodyBudget)
		// 回退到最后一个完整名（分隔符边界），避免截在名字中间
		if i := strings.LastIndex(truncated, ", "); i > 0 {
			truncated = truncated[:i]
		}
		degraded = head + truncated + tail
		// 兜底：任何分支都不输出超预算的字节（#126）
		if len(degraded) > budget {
			degraded, _ = textutil.TruncBytes(degraded, budget)
		}
	}
	return degraded
}

// useSkillIn use_skill 工具入参。
type useSkillIn struct {
	Name string `json:"name" jsonschema:"description=要加载的 skill 名（须在可用清单内）"`
}

// useSkillOut use_skill 工具出参。
// 自证字段（Name/Requested/Version/Checksum）供观测守卫校验「声明加载 A、实际返回 B」——
// 身份锚点是结果内容自报的规范名+校验和，不依赖事件流相邻顺序。
type useSkillOut struct {
	Name        string `json:"name,omitempty"`      // 解析后规范引用名（allowed 校验与守卫比对的基准）
	Requested   string `json:"requested,omitempty"` // 模型原始入参（别名命中时与 Name 不同）
	Version     string `json:"version,omitempty"`   // frontmatter version（Provider 未提供时为空）
	Checksum    string `json:"checksum,omitempty"`  // 内容校验和（sha256 hex 前 16 位）——绑定实际返回的 Content；截断时按截断产物重算（skillkit#67），不再与 Provider 全文口径一致
	Content     string `json:"content,omitempty"`
	Description string `json:"description,omitempty"`
	Error       string `json:"error,omitempty"`
}

// AsSkillTool 把"决策使用"包成 use_skill eino 工具：提示词只注入
// 可用 skill 清单（名称+描述，经 ListSkills），agent 按任务相关性自主
// 决定加载哪个全文——skill 多/大时不撑爆系统提示词。
//
// allowed 限定可加载的 skill 名（空 = 目录全量）；与静态注入互斥使用。
// 与 rag.KnowledgeService.AsTool 同范式。
//
// opts 可选：WithContentCap 限定单次返回全文上限（最终输出总字节，含尾部
// 截断声明；超限截断 + 尾部声明——LLM 可感知的诚实形态，不静默吞内容；
// 缺省 DefaultContentCap，≤0 = 不限）。
func AsSkillTool(p Provider, allowed []string, opts ...ToolOption) (tool.BaseTool, error) {
	if isNilValue(p) {
		return nil, fmt.Errorf("skill: provider 不能为 nil 或 typed-nil（工具执行期会在 Resolve 上 nil 解引用 panic）")
	}
	if _, ok := p.(Lister); !ok {
		return nil, fmt.Errorf("skill: provider 不支持发现（未实现 Lister），无法做决策使用")
	}
	set := map[string]bool{}
	for _, a := range allowed {
		set[a] = true
	}
	cfg := skillToolCfg{contentCap: DefaultContentCap}
	for _, o := range opts {
		o(&cfg)
	}

	t, err := utils.InferTool("use_skill",
		"加载指定 skill 的完整方法论内容（评分标准/检查清单/规范摘要）。"+
			"仅当任务与可用清单中某条 skill 的描述相关时调用。",
		runUseSkill(p, set, cfg))
	if err != nil {
		return nil, err
	}
	return t, nil
}

// isNilValue 接口值的 nil 判定（含包装在接口里的 typed-nil 指针）：只判
// p == nil 会放行 typed-nil，随后 p.Resolve 在 nil 接收者上 panic。
func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface, reflect.Func:
		return rv.IsNil()
	}
	return false
}

// runUseSkill use_skill 工具执行体：别名归一化 → allowed 校验 → Resolve → 截断。
func runUseSkill(p Provider, allowedSet map[string]bool, cfg skillToolCfg) func(ctx context.Context, in *useSkillIn) (*useSkillOut, error) {
	return func(ctx context.Context, in *useSkillIn) (*useSkillOut, error) {
		// 别名归一化：模型可能用清单里的展示名（frontmatter name）回填，
		// 加载与 allowed 校验一律以规范引用名为准
		name := in.Name
		if ar, ok := p.(AliasResolver); ok {
			if n, hit := ar.CanonicalName(ctx, in.Name); hit {
				name = n
			}
		}
		if len(allowedSet) > 0 && !allowedSet[name] {
			return &useSkillOut{Error: fmt.Sprintf("skill %q 不在允许清单内", name)}, nil
		}
		s, err := p.Resolve(ctx, Ref{Name: name})
		if err != nil {
			return &useSkillOut{Error: err.Error()}, nil
		}
		out := &useSkillOut{Name: name, Requested: in.Name, Version: s.Version,
			Checksum: s.Checksum, Content: s.Content, Description: s.Description}
		capContent(out, cfg.contentCap)
		return out, nil
	}
}

// skillToolCfg use_skill 工具装配配置（ToolOption 注入）。
type skillToolCfg struct {
	contentCap int // 全文上限字节；≤0 = 不限
}

// ToolOption AsSkillTool 装配选项。
type ToolOption func(*skillToolCfg)

// WithContentCap 限定 use_skill 单次返回全文上限（字节）——**最终输出总字节**
// （含尾部截断声明）不超过 n（skillkit#213）。超限截断并在尾部追加声明（模型
// 可感知，不静默吞内容）；≤0 = 不限。缺省 DefaultContentCap。
func WithContentCap(n int) ToolOption {
	return func(c *skillToolCfg) { c.contentCap = n }
}

// 截断声明的两级形态（skillkit#213）：
//
//   - truncatedNote 完整声明（固定尾注，约 146 字节）；
//   - minimalTruncatedNote 预算连完整声明都装不下时的最小声明——仍带省略标记
//     "…"，读者能分辨「这是被截断的产物」。
//
// 两者都计入 capBytes 预算：最终输出总字节 ≤ capBytes（含声明）。
const (
	truncatedNote        = "\n\n[系统提示] 技能全文超过上限已截断；以上为前缀内容，请基于已有信息继续，必要时申请平台侧拆分技能。"
	minimalTruncatedNote = "…（技能全文超上限已截断）"
)

// capContent 就地施加全文上限（截断 + 尾部声明；≤0 = 不限）。截断发生时
// Checksum 对**截断产物**重算（skillkit#67）：自证锚点的契约是「绑定实际
// 返回的内容」（Skill.Checksum 文档承诺），此前只截 Content、Checksum 仍是
// 全文的——守卫按设计做 sha256(content)[:16] == Checksum 比对，凡超上限的
// 合法截断必报假阳性（每次被误判成内容漂移/篡改），防护面要么全量误报、
// 要么被宿主整只关掉。重算用与两个 Provider 同一 canonical 单源
// contentChecksum，锚点在截断形态下依然可校验；未截断路径不受影响
// （Checksum 本就与 Content 一致）。
//
// 预算口径 = 最终输出总字节（含声明，skillkit#213）：声明从 capBytes 里先扣，
// 正文按剩余预算截断。此前先按 capBytes 截正文再拼约 146 字节声明，总长恒超
// 上限（cap=50 输出 196 字节）——与 RenderList 的 #126 同一契约：任何分支都不
// 输出超预算字节。预算装不下完整声明时退化为最小声明（仍保留正文前缀与省略
// 标记）；连最小声明都装不下时按预算截断最小声明（极小预算仍 ≤ cap、不切碎
// rune）。
func capContent(out *useSkillOut, capBytes int) {
	if capBytes <= 0 {
		return
	}
	// 未超限：原样返回，不重算 Checksum（Provider 口径本就与 Content 一致）。
	if len(out.Content) <= capBytes {
		return
	}
	note := truncatedNote
	bodyBudget := capBytes - len(note)
	if bodyBudget < 0 {
		// 完整声明装不下：退化为最小声明，余量仍给正文前缀
		note = minimalTruncatedNote
		bodyBudget = capBytes - len(note)
	}
	if bodyBudget < 0 {
		// 连最小声明都装不下：按预算截断最小声明（rune 对齐）
		out.Content, _ = textutil.TruncBytes(note, capBytes)
	} else {
		// TruncBytes：字节预算 + rune 对齐（截断可切出非法 UTF-8 尾字节，json
		// 序列化时退化为替换符）
		cut, _ := textutil.TruncBytes(out.Content, bodyBudget)
		out.Content = cut + note
	}
	// 兜底：任何分支都不输出超预算字节（与 RenderList #126 同款）
	if len(out.Content) > capBytes {
		out.Content, _ = textutil.TruncBytes(out.Content, capBytes)
	}
	out.Checksum = contentChecksum(out.Content)
}

// listEntryName 清单条目名出口消毒（oagentkit/skillkit#119）：Name 不是来自
// frontmatter 而是来自目录/文件名（FileProvider.ListSkills、Library.loadEntry），
// POSIX 只禁 `/` 与 NUL——`\n`、`#`、`*`、`<!--` 全部合法。它与 Title/
// Description 属同一半可信威胁模型：先折叠空白成单行（目录名本不应含空白，
// 折叠无损），再交 EscapeUntrusted 中和行首结构标记——保证名字不越出条目行。
func listEntryName(name string) string {
	return fence.EscapeUntrustedSingleLine(name)
}

// ListPrompt 渲染可用 skill 清单（注入提示词的决策依据，不含正文）。
// Name 来自目录/文件名，Title/Description 来自仓库内 markdown，均属半可信
// 内容（恶意命名/描述可夹带提示词注入指令）；消毒在出口统一兜底，不依赖调用方
// 自觉（目录写权限仍应收敛）。无 skill 返回空串；有则渲染为 markdown 列表。
// 加载名（Name）作为加粗主词——模型回填 use_skill 的名称必须与它一致；
// 展示名（Title，frontmatter name）仅作括注。
func ListPrompt(metas []Meta) string {
	if len(metas) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("可用 skill 清单（如任务相关，用 use_skill 工具加载全文）：\n")
	for _, m := range metas {
		name := listEntryName(m.Name)
		// Description 同属半可信且可为多行（YAML 块标量/双引号 \n 转义）：
		// 先折叠单行再消毒（oagentkit/skillkit#188）——只做 EscapeUntrusted
		// 挡不住纯文本顶格伪指令行越出条目（guardx#242 点名的残余面）。
		desc := fence.EscapeUntrustedSingleLine(m.Description)
		if desc == "" {
			desc = "（无描述）"
		}
		if m.Title != "" && m.Title != m.Name {
			// Title 同属半可信（frontmatter name 引号标量可含 \n 转义），与
			// Description 同一消毒口径（oagentkit/skillkit#34）：此前裸拼进
			// 行首括注——description 里的注入被中和、title 里的原样越出条目，
			// 同一威胁模型开了旁路。先折叠单行再消毒：折叠后的行首结构标记
			// 由 EscapeUntrusted 中和。
			title := fence.EscapeUntrustedSingleLine(m.Title)
			fmt.Fprintf(&b, "- **%s**（%s）：%s\n", name, title, desc)
		} else {
			fmt.Fprintf(&b, "- **%s**：%s\n", name, desc)
		}
	}
	return b.String()
}

// ---------- 变量渲染（对齐 eino FString） ----------

// Format 按 eino FString（pyfmt，{var} 占位）渲染 skill 内容。
// 底层复用 schema.Message 的 MessagesTemplate 实现——与 eino 提示词模板同语义：
//
//	content := "以 {language} 审查，输出不超过 {max_items} 条。"
//	out, err := skill.Format(ctx, content, map[string]any{"language": "Go", "max_items": 5})
func Format(ctx context.Context, content string, vars map[string]any) (string, error) {
	tpl := &schema.Message{Content: content}
	msgs, err := tpl.Format(ctx, vars, schema.FString)
	if err != nil {
		return "", fmt.Errorf("skill: 模板渲染失败: %w", err)
	}
	if len(msgs) != 1 {
		return "", fmt.Errorf("skill: 模板渲染出 %d 条消息，应为 1", len(msgs))
	}
	return msgs[0].Content, nil
}
