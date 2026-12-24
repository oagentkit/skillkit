package skill

import (
	"context"
	"fmt"

	adkskill "github.com/cloudwego/eino/adk/middlewares/skill"
)

// ADKBackend 把进程内技能库 Library 适配为 eino adk/middlewares/skill.Backend
// （oagentkit/skillkit#182）：adk 宿主用 NewMiddleware(&adkskill.Config{Backend: NewADKBackend(lib)})
// 一条中间件拿到与 skillkit 同源的技能清单/加载能力，并白拿 eino 的
// context: fork/fork_with_context 子 agent 与 per-skill model 覆盖。
//
// 映射：
//   - List → Library.ListSkills（Meta → adkskill.FrontMatter：Name/Description/
//     Context/Agent/Model 原样透传）；
//   - Get → Library.Resolve（先经 CanonicalName 归一展示名别名，再取正文；
//     正文已剥 frontmatter，与 eino filesystem backend 的 Content 口径一致）。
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
			Name:        m.Name,
			Description: m.Description,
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
	if canonical, ok := b.lib.CanonicalName(ctx, name); ok {
		name = canonical
	}
	sk, err := b.lib.Resolve(ctx, Ref{Name: name})
	if err != nil {
		return adkskill.Skill{}, err
	}
	meta := b.lib.byName[name].Meta
	return adkskill.Skill{
		FrontMatter: adkskill.FrontMatter{
			Name:        name,
			Description: sk.Description,
			Context:     adkskill.ContextMode(meta.Context),
			Agent:       meta.Agent,
			Model:       meta.Model,
		},
		Content: sk.Content,
	}, nil
}
