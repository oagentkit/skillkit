package skill

import (
	"context"
	"fmt"
	"slices"
	"strings"

	adkskill "github.com/cloudwego/eino/adk/middlewares/skill"

	"github.com/oagentkit/guardx/fence"
)

// ADKBackend 把进程内技能库 Library 适配为 eino adk/middlewares/skill.Backend
// （oagentkit/skillkit#182）：adk 宿主用 NewMiddleware(&adkskill.Config{Backend: NewADKBackend(lib)})
// 一条中间件拿到与 skillkit 同源的技能清单/加载能力，并白拿 eino 的
// context: fork/fork_with_context 子 agent 与 per-skill model 覆盖。
//
// 映射：
//   - List → Library.ListSkills（Meta → adkskill.FrontMatter：Name/Description
//     走半可信文本单行消毒后再交给 eino；Context/Agent/Model 原样透传）；
//   - Get → Library.Resolve（先经 CanonicalName 归一展示名别名，再取正文；
//     正文已剥 frontmatter，与 eino filesystem backend 的 Content 口径一致）。
//
// FrontMatter.Name 字段语义（skillkit#186）：eino 既有 List 渲染工具描述、又用
// 同名回查 Get，二者共用同一字段。本适配器把它明确为**消毒后的展示名**——
// eino 的 text/template 直接把它与 Description 渲染进模型可见描述，未经消毒
// 会绕过 ListPrompt 的 fence 口径。调用身份（Library 规范名）与展示名分开：
// Get 先按规范名/别名解析，未命中再用同一单行消毒口径把展示名反查回规范名，
// 所以清单里折叠/中和过的名字仍能原样回填加载。
//
// 边界：skillkit 的渐进披露预算降级/fence 消毒/checksum 自证仍在 skillkit 本体
// （AsSkillTool 路径）；本适配器只做接口桥接。Library 是虚拟库无物理目录 ⇒
// BaseDirectory 为空串（需要相对文件访问的 fork 场景由宿主 AgentHub 处理）。
type ADKBackend struct {
	lib *Library
}

var _ adkskill.Backend = (*ADKBackend)(nil)

// NewADKBackend 包装 Library（nil 时返回非 nil 适配器，调用期 fail-loud）。
func NewADKBackend(lib *Library) *ADKBackend {
	return &ADKBackend{lib: lib}
}

// List 实现 adkskill.Backend：按 Name 字典序返回技能清单（Library.ListSkills 已排序）。
func (b *ADKBackend) List(ctx context.Context) ([]adkskill.FrontMatter, error) {
	if b == nil || b.lib == nil {
		return nil, fmt.Errorf("skill: ADKBackend 未装配 Library")
	}
	metas, err := b.lib.ListSkills(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]adkskill.FrontMatter, 0, len(metas))
	for _, m := range metas {
		out = append(out, adkskill.FrontMatter{
			Name:        fence.EscapeUntrustedSingleLine(m.Name),
			Description: fence.EscapeUntrustedSingleLine(m.Description),
			Context:     adkskill.ContextMode(m.Context),
			Agent:       m.Agent,
			Model:       m.Model,
		})
	}
	return out, nil
}

// Get 实现 adkskill.Backend：按规范名（或 frontmatter 展示名别名）加载技能。
func (b *ADKBackend) Get(ctx context.Context, name string) (adkskill.Skill, error) {
	if b == nil || b.lib == nil {
		return adkskill.Skill{}, fmt.Errorf("skill: ADKBackend 未装配 Library")
	}
	canonical, err := b.resolveName(ctx, name)
	if err != nil {
		return adkskill.Skill{}, err
	}
	sk, err := b.lib.Resolve(ctx, Ref{Name: canonical})
	if err != nil {
		return adkskill.Skill{}, err
	}
	meta := b.lib.byName[canonical].Meta
	return adkskill.Skill{
		FrontMatter: adkskill.FrontMatter{
			Name:        fence.EscapeUntrustedSingleLine(canonical),
			Description: fence.EscapeUntrustedSingleLine(sk.Description),
			Context:     adkskill.ContextMode(meta.Context),
			Agent:       meta.Agent,
			Model:       meta.Model,
		},
		Content: sk.Content,
	}, nil
}

// resolveName 把 Get 入参解析为 Library 规范名。顺序：
//  1. CanonicalName（规范名/展示名别名，既有契约）；
//  2. 清单展示名反查：List 出口经 EscapeUntrustedSingleLine 折叠/中和后可能与
//     规范名逐字不同（目录名含换行/行首结构标记），模型会把展示名原样回填；
//     用同一消毒口径比较，把展示名映射回唯一规范名，命中多个则显式报错
//     （不静默选第一个）；未命中保留原入参交由 Resolve 给出标准未找到错误。
func (b *ADKBackend) resolveName(ctx context.Context, name string) (string, error) {
	if canonical, ok := b.lib.CanonicalName(ctx, name); ok {
		return canonical, nil
	}
	display := strings.TrimSpace(name)
	if display == "" {
		return name, nil
	}
	want := fence.EscapeUntrustedSingleLine(display)
	var matches []string
	for canonical := range b.lib.byName {
		if fence.EscapeUntrustedSingleLine(canonical) == want {
			matches = append(matches, canonical)
		}
	}
	switch len(matches) {
	case 0:
		return name, nil
	case 1:
		return matches[0], nil
	default:
		slices.Sort(matches)
		return "", fmt.Errorf("skill: ADKBackend 展示名 %q 匹配到多个技能 %v", display, matches)
	}
}
