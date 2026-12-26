package skill

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oagentkit/skillkit/pack"
)

// 技能生命周期常量（通用概念，非特定平台专属）。
const (
	ModeStatic     = "static"    // 全文注入系统提示
	ModeOnDemand   = "on_demand" // 决策式：清单 + use_skill 按需加载
	DefaultVersion = "0.0.0"

	MaturityExperimental = "experimental"
	MaturityStable       = "stable"
	MaturityFrozen       = "frozen"
	MaturityDeprecated   = "deprecated"
)

// MCPDep 技能对 MCP server 的依赖声明（静态契约：血缘展示与加载期对账用，
// 不做运行时派发拦截）。Tools 为本技能实际用到的工具名（血缘展示 + 清单对账）；
// MinVersion 为对 server 契约清单 version 的下限声明（SemVer，警告级对账）。
type MCPDep struct {
	Server     string   `yaml:"server" json:"server"`
	Tools      []string `yaml:"tools,omitempty" json:"tools,omitempty"`
	MinVersion string   `yaml:"min_version,omitempty" json:"min_version,omitempty"`
	Comment    string   `yaml:"comment,omitempty" json:"comment,omitempty"`
}

// Deprecated 弃用窗口（maturity=deprecated 时 RemoveAfter 必填，YYYY-MM-DD）。
type Deprecated struct {
	Reason      string `yaml:"reason,omitempty" json:"reason,omitempty"`
	ReplacedBy  string `yaml:"replaced_by,omitempty" json:"replaced_by,omitempty"` // 替代技能名（可空）
	RemoveAfter string `yaml:"remove_after,omitempty" json:"remove_after,omitempty"`
}

// LibMeta 技能完整元数据（渐进披露清单 + 生命周期管理）。
// JSON 标签即对外 API 契约（名册/血缘面），变更须同步消费方。
// yaml 标签即 SKILL.md frontmatter 契约的**已知字段子集**（ParseRichFrontmatter
// 的承接结构）：schema 外的键由 RewriteMode 的 node 手术路径原样保留
// （oagentkit/skillkit#57），不经本结构体——结构体 round-trip 会删未知键。
type LibMeta struct {
	Name        string   `yaml:"name,omitempty" json:"name"`
	Title       string   `yaml:"-" json:"-"` // frontmatter name（展示名）；目录名规范
	Description string   `yaml:"description,omitempty" json:"description"`
	Mode        string   `yaml:"mode" json:"mode"`
	Version     string   `yaml:"version,omitempty" json:"version,omitempty"`
	Maturity    string   `yaml:"maturity,omitempty" json:"maturity,omitempty"`
	RequiresMCP []MCPDep `yaml:"requires_mcp,omitempty" json:"requires_mcp,omitempty"`
	// RequiresConfig 技能依赖的集成配置类型（bianque 集成平面）：如 [rag, s3]。
	// 声明级契约——缺失由调用方告警，不拦截加载。
	RequiresConfig []string    `yaml:"requires_config,omitempty" json:"requires_config,omitempty"`
	Deprecated     *Deprecated `yaml:"deprecated,omitempty" json:"deprecated,omitempty"`
	Provides       []string    `yaml:"provides,omitempty" json:"provides,omitempty"` // 能力标签（登记/展示；重复声明由调用方告警）
	Compatibility  string      `yaml:"compatibility,omitempty" json:"compatibility,omitempty"`
	// Context/Agent/Model 是 eino adk/middlewares/skill 的 frontmatter 扩展键
	// （skillkit#182 Backend 适配面）：context=fork/fork_with_context 让技能跑
	// 子 agent；agent 选 AgentHub 工厂名；model 走 per-skill 模型覆盖。
	// 原样承接不改变 skillkit 既有决策式加载语义。
	Context string `yaml:"context,omitempty" json:"context,omitempty"`
	Agent   string `yaml:"agent,omitempty" json:"agent,omitempty"`
	Model   string `yaml:"model,omitempty" json:"model,omitempty"`
	Source  string `yaml:"-" json:"source"` // 来源前缀标签
	Path    string `yaml:"-" json:"-"`      // SKILL.md 相对路径
}

// DeprecationExpired 弃用窗口是否已过（remove_after 当日结束算未过期）。
//
// 时区口径 = **UTC 日历日**（oagentkit/skillkit#39）：remove_after 是裸日期
// 无时区语义，此前按 time.Local 解析——过期边界随宿主时区漂移最多一天
// （容器 UTC 与业务东八区对「2026-11-06 是否已过期」差一整天），且与
// agent-memory Resolver 的 UTC 口径跨包两套哲学。统一 UTC：裸日期的自然
// 参照就是 UTC 日历日，跨宿主可复现。
func (m LibMeta) DeprecationExpired(now time.Time) bool {
	if m.Maturity != MaturityDeprecated || m.Deprecated == nil || m.Deprecated.RemoveAfter == "" {
		return false
	}
	d, err := time.ParseInLocation("2006-01-02", m.Deprecated.RemoveAfter, time.UTC)
	if err != nil {
		// 解析失败仅防御性返回 false：历法合法性已由 Validate 在加载期
		// fail-closed 拦截（oagentkit/skillkit#45），Library 路径到不了这里。
		return false
	}
	return now.After(d.Add(24*time.Hour - time.Nanosecond))
}

var (
	semverRe = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	dateRe   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// Context 合法值（与 eino adk/middlewares/skill.ContextMode 同值；空串=inline）。
// 非法值在 eino 侧会落进 default 分支被当 inline 执行——「子 agent 隔离/上下文
// 分叉」的预期边界静默丢失（skillkit#187），故加载期 fail-fast 拦截。
const (
	contextFork            = "fork"
	contextForkWithContext = "fork_with_context"
)

// Validate 元数据硬校验（加载期 fail-fast；错误信息带「字段: 消息」定位）。
//   - mode/maturity 枚举；version 须为 SemVer（缺省 0.0.0 合法）；
//   - maturity=deprecated 必须带 deprecated.remove_after（YYYY-MM-DD）——弃用必须有窗口终点；
//   - requires_mcp[].server 非空；
//   - context 仅允许空串/fork/fork_with_context，fork 类要求 agent 非空
//     （skillkit#187：防止拼写错误静默退回 inline、agent 缺失拖到运行时报错）。
func (m LibMeta) Validate() error {
	switch m.Mode {
	case ModeStatic, ModeOnDemand:
	default:
		return fmt.Errorf("skill: mode 非法 %q（static|on_demand）", m.Mode)
	}
	switch m.Maturity {
	case MaturityExperimental, MaturityStable, MaturityFrozen, MaturityDeprecated:
	default:
		return fmt.Errorf("skill: maturity 非法 %q（experimental|stable|frozen|deprecated）", m.Maturity)
	}
	if m.Version != "" && m.Version != DefaultVersion && !semverRe.MatchString(m.Version) {
		return fmt.Errorf("skill: version 非法 %q（SemVer）", m.Version)
	}
	if m.Maturity == MaturityDeprecated {
		if err := validateDeprecated(m.Deprecated); err != nil {
			return err
		}
	}
	switch m.Context {
	case "", contextFork, contextForkWithContext:
	default:
		return fmt.Errorf("skill: context 非法 %q（空|fork|fork_with_context）", m.Context)
	}
	if m.Context == contextFork || m.Context == contextForkWithContext {
		if strings.TrimSpace(m.Agent) == "" {
			return fmt.Errorf("skill: context=%s 时 agent 不能为空", m.Context)
		}
	}
	for i, dep := range m.RequiresMCP {
		if dep.Server == "" {
			return fmt.Errorf("skill: requires_mcp[%d].server 不能为空", i)
		}
	}
	return nil
}

// validateDeprecated 弃用元数据校验：必须有 remove_after 且为 YYYY-MM-DD 的
// 真实历法日。
func validateDeprecated(d *Deprecated) error {
	if d == nil || d.RemoveAfter == "" {
		return fmt.Errorf("skill: maturity=deprecated 必须填写 deprecated.remove_after（YYYY-MM-DD）")
	}
	if !dateRe.MatchString(d.RemoveAfter) {
		return fmt.Errorf("skill: deprecated.remove_after 非法 %q（YYYY-MM-DD）", d.RemoveAfter)
	}
	// 历法校验（oagentkit/skillkit#45）：regex 只验形态，「2026-13-45」「2027-02-30」
	// 同样放行；而 DeprecationExpired 对 time.Parse 失败恒 false——非法日期=
	// 弃用窗口永不过期（静默无限期）。fail-closed：历法合法性前置到加载期 Validate。
	if _, err := time.Parse("2006-01-02", d.RemoveAfter); err != nil {
		return fmt.Errorf("skill: deprecated.remove_after 非法日期 %q（YYYY-MM-DD，须为真实历法日）", d.RemoveAfter)
	}
	return nil
}

// LibEntry 库内单技能。
type LibEntry struct {
	Full string // 全文（含 frontmatter）
	Body string // 剥 frontmatter 正文
	Meta LibMeta
	sum  string // 正文 checksum（装载期算好；库不可变故 Resolve 免重算）
}

// Library 进程内技能库（可热替换；装载后只读，热替换=换新实例）。
// 实现 Provider / Lister / AliasResolver。
// 注意：AsSkillTool/Ask 等在装配期捕获 Provider，换新实例不会穿透已建工具
// （skillkit#127）——reload 后需用新实例重新装配，或重新调用 Provider()。
type Library struct {
	byName map[string]LibEntry
	// byTitle 展示名（frontmatter name）→ 目录名反查（装载期建；同名 Title
	// 先到先得，免 CanonicalName 每次线性扫全库）。
	byTitle map[string]string
}

// LoadOption LoadFromFS 选项。
type LoadOption func(*loadConfig)

type loadConfig struct {
	// prefixes 额外扫描前缀（相对 fsys 根）；每个前缀下一层子目录名=技能名。
	// 缺省：扫描根下 `_shared/skills` 与各非 `_` 前缀目录的 `skills/`。
	extraPrefixes []string
	// defaultMaturity 按 source 标签返回缺省成熟度；nil 时 _shared=frozen，其余=experimental。
	defaultMaturity func(source string) string
}

// WithExtraPrefix 追加扫描前缀（如 "custom/skills"）。
func WithExtraPrefix(p string) LoadOption {
	return func(c *loadConfig) { c.extraPrefixes = append(c.extraPrefixes, p) }
}

// WithDefaultMaturity 覆盖缺省成熟度推断。
func WithDefaultMaturity(f func(source string) string) LoadOption {
	return func(c *loadConfig) { c.defaultMaturity = f }
}

// LoadFromFS 扫描 FS 构建技能库。
// 布局：`_shared/skills/<名>/SKILL.md`（共享）与 `<包>/skills/<名>/SKILL.md`（包自带）。
// 名字取目录名，全局唯一；重名报错（fail-fast）。
func LoadFromFS(fsys fs.FS, opts ...LoadOption) (*Library, error) {
	cfg := &loadConfig{}
	for _, o := range opts {
		o(cfg)
	}
	if cfg.defaultMaturity == nil {
		cfg.defaultMaturity = func(source string) string {
			if source == "_shared" {
				return MaturityFrozen
			}
			return MaturityExperimental
		}
	}

	lib := &Library{byName: map[string]LibEntry{}, byTitle: map[string]string{}}

	// 布局约定（_shared 基线 + 非 _ 前缀包目录）以 pack.LayoutDirs 为单一事实源。
	baseline, packs, err := pack.LayoutDirs(fsys)
	if err != nil {
		return nil, err
	}
	prefixes := []string{path.Join(baseline, "skills")}
	for _, p := range packs {
		prefixes = append(prefixes, path.Join(p, "skills"))
	}
	prefixes = append(prefixes, cfg.extraPrefixes...)

	for _, prefix := range prefixes {
		if err := loadPrefix(fsys, prefix, cfg, lib); err != nil {
			return nil, err
		}
	}
	return lib, nil
}

// loadPrefix 扫描前缀下一层子目录装载技能。目录不存在=无技能（合法布局形态）；
// 其余 FS 故障（权限/IO）上抛——静默吞掉会把坏库装配成空库且无任何信号。
func loadPrefix(fsys fs.FS, prefix string, cfg *loadConfig, lib *Library) error {
	sub, err := fs.ReadDir(fsys, prefix)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("skill: 扫描 %s 失败: %w", prefix, err)
	}
	source := strings.TrimSuffix(prefix, "/skills")
	for _, d := range sub {
		if !d.IsDir() {
			continue
		}
		if err := loadEntry(fsys, prefix, source, d.Name(), cfg, lib); err != nil {
			return err
		}
	}
	return nil
}

// loadEntry 单技能条目装载：读文件 → 解析 → 默认填充 → 校验 → 入库。
// 无 SKILL.md 的目录跳过；读取故障（权限/IO）上抛；重名 fail-fast。
func loadEntry(fsys fs.FS, prefix, source, name string, cfg *loadConfig, lib *Library) error {
	p := path.Join(prefix, name, "SKILL.md")
	data, err := fs.ReadFile(fsys, p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // 无 SKILL.md 的目录（非技能内容）跳过
		}
		return fmt.Errorf("skill: 读取 %s 失败: %w", p, err)
	}
	if _, dup := lib.byName[name]; dup {
		return fmt.Errorf("skill: 技能名重复: %s（%s）", name, p)
	}
	meta, body, err := ParseRichFrontmatter(name, string(data))
	if err != nil {
		return fmt.Errorf("skill: %s: %w", p, err)
	}
	meta.Source = source
	meta.Path = p
	if meta.Maturity == "" {
		meta.Maturity = cfg.defaultMaturity(meta.Source)
	}
	if meta.Version == "" {
		meta.Version = DefaultVersion
	}
	if meta.Mode == "" {
		meta.Mode = ModeStatic
	}
	if err := meta.Validate(); err != nil {
		return fmt.Errorf("skill: %s: %w", p, err)
	}
	// Title 归一化对齐 FileProvider（skillkit#86）：展示名与规范引用名相同
	// 时置空——「避免展示名与引用名重复」的字段契约（Meta.Title doc）在两
	// Provider 一个口径；此前 Library 原样透传，同一份 SKILL.md 两侧
	// Meta.Title 分别为空串与引用名。
	if meta.Title == name {
		meta.Title = ""
	}
	lib.byName[name] = LibEntry{Full: string(data), Body: body, Meta: meta, sum: contentChecksum(body)}
	if meta.Title != "" && meta.Title != name {
		// 同 Title 多技能时取目录名字典序最小者（确定性规则——FileProvider 的
		// 字典序扫描 + 后者覆盖与这里装载序先到先得曾给出不同归一化结果）。
		if prev, exists := lib.byTitle[meta.Title]; !exists || name < prev {
			lib.byTitle[meta.Title] = name
		}
	}
	return nil
}

// Get 取技能全文（含 frontmatter）。
func (l *Library) Get(name string) (string, bool) {
	if l == nil {
		return "", false
	}
	e, ok := l.byName[name]
	return e.Full, ok
}

// Body 取剥离 frontmatter 的正文。
func (l *Library) Body(name string) (string, bool) {
	if l == nil {
		return "", false
	}
	e, ok := l.byName[name]
	return e.Body, ok
}

// Has 技能是否存在。
func (l *Library) Has(name string) bool {
	if l == nil {
		return false
	}
	_, ok := l.byName[name]
	return ok
}

// Describe 技能元数据（未知名字返回仅含名字的零值）。
func (l *Library) Describe(name string) LibMeta {
	if l == nil {
		return LibMeta{Name: name}
	}
	if m, ok := l.byName[name]; ok {
		return m.Meta
	}
	// miss 路径与 nil 接收者同口径（oagentkit/skillkit#84）：注释承诺「未知
	// 名字返回仅含名字的零值」，此前正常路径 miss 返回零值 LibMeta（Name=""），
	// 同一函数两种 miss 语义。
	return LibMeta{Name: name}
}

// Names 全部技能名（字典序稳定——消费链直接拼提示词/比对清单文本，map 迭代
// 序的随机输出曾令字节级稳定前缀不可复现）。
func (l *Library) Names() []string {
	if l == nil {
		return nil
	}
	out := make([]string, 0, len(l.byName))
	for n := range l.byName {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Resolve 实现 Provider（决策式加载：剥 frontmatter 正文 + canonical checksum——
// 口径与 FileProvider 一致，见 Skill.Checksum）。
//
// Source 校验与 FileProvider 逐字同口径（oagentkit/skillkit#122）：空 = "file"，
// 非 file 报「暂未实现」——此前 Library 全程不读 ref.Source，同一引用在
// FileProvider 被拒、在 Library 静默返回，同接口两实现的来源维度口径分裂。
func (l *Library) Resolve(_ context.Context, ref Ref) (*Skill, error) {
	if l == nil {
		return nil, fmt.Errorf("skill: 技能库未装配")
	}
	if ref.Source == "" {
		ref.Source = "file"
	}
	if ref.Source != "file" {
		return nil, fmt.Errorf("skill: 来源 %q 暂未实现（仅支持 file），ref=%s", ref.Source, ref.Name)
	}
	e, ok := l.byName[ref.Name]
	if !ok {
		return nil, fmt.Errorf("skill: 技能 %q 不存在", ref.Name)
	}
	// Version 请求约束兑现（oagentkit/skillkit#37）：此前 Library 完全忽略
	// 该字段——请求 2.0.0 静默返回 1.0.0。精确匹配；区间约束走 Decl 面构建 ref
	if ref.Version != "" && e.Meta.Version != ref.Version {
		return nil, fmt.Errorf("skill: 技能 %s 版本不符：请求 %s，库内 %s", ref.Name, ref.Version, e.Meta.Version)
	}
	return &Skill{
		Name:        ref.Name,
		Version:     e.Meta.Version,
		Description: e.Meta.Description,
		Content:     e.Body,
		Checksum:    e.sum, // 装载期已算——库只读，正文不变无需每次重算 sha256
	}, nil
}

// ListSkills 实现 Lister（渐进披露清单，不含正文；按 Name 字典序稳定）。
func (l *Library) ListSkills(_ context.Context) ([]Meta, error) {
	if l == nil {
		return nil, nil
	}
	out := make([]Meta, 0, len(l.byName))
	for n, e := range l.byName {
		out = append(out, Meta{
			Name:        n,
			Title:       e.Meta.Title,
			Version:     e.Meta.Version,
			Description: e.Meta.Description,
			Context:     e.Meta.Context,
			Agent:       e.Meta.Agent,
			Model:       e.Meta.Model,
		})
	}
	slices.SortFunc(out, func(a, b Meta) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// CanonicalName 实现 AliasResolver：frontmatter name（展示名）→ 目录名。
// 纯内存查询，ctx 仅随接口签名透传（无取消点）。
func (l *Library) CanonicalName(_ context.Context, name string) (string, bool) {
	if l == nil {
		return "", false
	}
	if _, ok := l.byName[name]; ok {
		return name, true
	}
	if n, ok := l.byTitle[name]; ok {
		return n, true
	}
	return "", false
}

// Provider 返回自身作为决策式 Provider（读的是**本实例**的只读快照；
// 热替换=LoadFromFS 换新实例，已装配的工具不会自动切换——AsSkillTool 在
// 装配期捕获 Provider，reload 后须重建工具或重新取 Provider 再装配。
// oagentkit/skillkit#127：此前 doc 称「热替换场景每次读当前库」，与
// Library doc「装载后只读，热替换=换新实例」自相矛盾——按实现修正文档。）
func (l *Library) Provider() Provider { return l }

// 编译期断言。
var (
	_ Provider      = (*Library)(nil)
	_ Lister        = (*Library)(nil)
	_ AliasResolver = (*Library)(nil)
)

// DeprecatedExpiredInUse 列出「弃用窗口已过且仍被 used 引用」的技能名（调用方的
// reload/lint 失败清单）。used 为 技能名 → 引用方列表；未引用的过期弃用不阻塞加载。
func (l *Library) DeprecatedExpiredInUse(used map[string][]string, now time.Time) []string {
	if l == nil {
		return nil
	}
	var out []string
	for name, e := range l.byName {
		if len(used[name]) == 0 {
			continue
		}
		if e.Meta.DeprecationExpired(now) {
			out = append(out, name)
		}
	}
	slices.Sort(out) // 失败清单确定性排序（reload/lint 断言可复现）
	return out
}
