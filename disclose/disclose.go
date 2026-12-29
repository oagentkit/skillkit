package disclose

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/oekit/pkg/errors"
)

// Skill 一个技能的**披露元数据**（不含正文：正文归宿主投递）。
type Skill struct {
	// Name 技能名（唯一，模型按它点名）。
	Name string
	// Description 一句话描述（相关度打分用）。
	Description string
	// Resources 该技能能处理的资源路径/后缀，只有三种显式形态（见 match.go
	// 的匹配口径）：目录前缀（如 "deploy/"）、后缀（如 ".vue"）、路径段
	// （如 "src/logs"，按连续完整路径段匹配）。
	//
	// 不做 glob：含 "*"/"?" 的声明在 New 加载期报错（不静默接受，issue #207）——
	// 匹配内核不做 glob 展开，glob 形态永远不命中。
	Resources []string
	// Tags 自由标签（宿主可用它做粗筛）。
	Tags []string
}

// Catalog 已登记的技能集合。
//
// # 副本口径（全覆盖）
//
// Skill.Resources 与 Skill.Tags 是引用类型。构造期从宿主入参深拷贝一次；
// Disclose 交出 Scored / Skills 前再深拷贝一次（cloneSkill）。调用方拿到的
// 都是自己的副本——构造后改写宿主原变量、或原地改写披露结果，都改不动目录
// （与 tooldisclose 的副本口径同源，issue #377）。
type Catalog struct {
	skills []entry
	byName map[string]Skill
}

// entry 目录成员 + 打分会用到的小写形态。
//
// # 为什么把派生形态存下来
//
// 披露是大小写无关的，而打分在**内层循环**里取值：描述要对着每一个查询词判一次包含。
// 现算的写法是 strings.ToLower(s.Description) 写在 `for w := range words` 里——
// 同一份描述被小写化 len(words) 次/技能。而含非 ASCII 的串走 ToLower 的 rune 映射
// 慢路径（unicode.lookupCaseRange），实测 100 技能 × 8 词的中文目录每次披露要
// 1.6–2.4 ms，改造后降到几十微秒。
//
// 目录成员在 New 之后不再变化（没有任何增删入口），故这份派生值算一次即与真相同寿。
// 内存代价：只有**真含大写**的串才多占一份（strings.ToLower 在无字符改变时原样
// 返回入参），中文为主的描述因此与原文共用同一份字节。
type entry struct {
	skill          Skill
	lowerName      string
	lowerDesc      string
	lowerTags      []string
	lowerResources []string
}

// cloneSkill 深拷贝 Skill 的引用字段（Resources / Tags）。
//
// 只有这两处是引用类型（其余是 string，值语义天然安全），故拷贝点集中在这里：
// New 入口一次、Disclose 出口两处（Scored 与 Skills）。见 Catalog 的副本口径。
func cloneSkill(s Skill) Skill {
	s.Resources = slices.Clone(s.Resources)
	s.Tags = slices.Clone(s.Tags)
	return s
}

// New 建目录并做**加载期自检**。
//
// 自检项（任一不满足即报错，不静默去重/取第一个）：
//
//   - 名字非空且唯一（重名会让「点名」指到两个技能，而判定方无从知道是哪个）。
//     唯一性按 normalizeSkillName 归一（TrimSpace + 小写）后判定，与点名 /
//     Exclude / 名称包含的匹配口径同源（skillkit#212）：此前按原值字节比较，
//     "Vue" 与 "vue" 可同时入目录——点名返回两条同分（score=1000）技能、顺序
//     由名字字典序决定，Exclude 一条连带排掉另一条；
//   - 描述非空（没有描述就无法按相关度打分，它只能靠点名命中——那等于假装登记了）；
//   - 资源项非空串（空串会匹配一切，把一个技能变成万能匹配）；
//   - 资源项不含 glob 字符 "*"/"?"（匹配内核不做 glob，只认目录前缀/后缀/
//     路径段三种显式形态；glob 形态永远不命中，静默接受会让该技能的资源
//     披露通道无声失效，issue #207）。
func New(skills []Skill) (*Catalog, error) {
	c := &Catalog{byName: make(map[string]Skill, len(skills))}
	for _, s := range skills {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			return nil, errors.New("disclose: 技能名为空（点名与留痕都无从定位）")
		}
		// 判重键与点名/Exclude 同一归一化口径（normalizeSkillName，skillkit#212）。
		// 撞名报错点名两侧原写法，便于宿主定位到底是哪两条冲突。
		key := normalizeSkillName(name)
		if prev, ok := c.byName[key]; ok {
			return nil, fmt.Errorf("disclose: 技能名 %q 与 %q 重复（大小写与首尾空格归一后同名，点名会指到两个技能）", prev.Name, name)
		}
		if strings.TrimSpace(s.Description) == "" {
			return nil, fmt.Errorf("disclose: 技能 %q 没有描述（只能靠点名命中，等于假装登记了）", name)
		}
		for _, r := range s.Resources {
			if strings.TrimSpace(r) == "" {
				return nil, fmt.Errorf("disclose: 技能 %q 有空的资源项（空串会匹配一切）", name)
			}
			if strings.ContainsAny(r, "*?") {
				return nil, fmt.Errorf("disclose: 技能 %q 的资源项 %q 含 glob 字符（匹配内核不做 glob，只认目录前缀/后缀/路径段三种形态；glob 形态永远不命中）", name, r)
			}
		}
		s.Name = name
		// 入口侧深拷贝：目录不得留存调用方的切片（宿主在 New 之后改写原变量
		// 是常见写法，issue #377）。
		s = cloneSkill(s)
		c.skills = append(c.skills, entry{
			skill:          s,
			lowerName:      key,
			lowerDesc:      strings.ToLower(s.Description),
			lowerTags:      lowerEach(s.Tags),
			lowerResources: lowerDeclared(s.Resources),
		})
		c.byName[key] = s
	}
	slices.SortFunc(c.skills, func(a, b entry) int { return strings.Compare(a.skill.Name, b.skill.Name) })
	return c, nil
}

// Query 一次披露请求。
type Query struct {
	// Mention 点名（用户/程序明确提到的技能名，可空）。
	Mention string
	// Text 当前任务的自然语言描述（相关度打分用）。
	Text string
	// Resources 当前上下文里涉及的文件路径（资源匹配用）。
	Resources []string
	// Exclude 已披露过的技能（**不重复披露**：重复注入会挤占窗口且没有新信息）。
	Exclude []string
}

// Budget 披露预算。
type Budget struct {
	// Max 最多披露几个（<=0 表示不限制数量）。
	Max int
	// MaxBytes 元数据字节上限（<=0 表示不限制）。
	//
	// 计量口径是**实际交付的元数据**（MetadataBytes：Name + Description +
	// Tags + Resources），不是只算 name+description：宿主拿到的就是整个 Skill，
	// 计费口径与交付口径必须是同一份（issue #289）。
	MaxBytes int
}

// MetadataBytes 一条技能作为披露元数据实际占用的字节数：Name + Description +
// 全部 Tags + 全部 Resources（按 UTF-8 字节计）。
//
// 为什么不含分隔符/容器开销：这是一个**可对账的口径**——预算是宿主给的，
// 宿主需要能自己算一遍并与披露结果对上。计费与交付共用这一份实现，不另写一套。
func MetadataBytes(s Skill) int {
	n := len(s.Name) + len(s.Description)
	for _, r := range s.Resources {
		n += len(r)
	}
	for _, t := range s.Tags {
		n += len(t)
	}
	return n
}

// Scored 一个候选及其分数（留着让宿主能解释「为什么是它」）。
type Scored struct {
	Skill Skill
	Score int
}

// Result 披露结果。
type Result struct {
	// Skills 按分数降序（同分按名字）挑出的技能。
	Skills []Skill
	// Scored 全部候选的完整打分（含未入选者，留痕用）。
	Scored []Scored
	// Truncated 是否因预算裁掉了候选。
	Truncated bool
	// Reason 空结果或裁剪的原因（人读；空结果时必须写）。
	Reason string
}

// 打分权重。点名必须压过一切相关度信号：用户已经明确表达过的意图不该被
// 「描述里有几个词相同」盖过去。
const (
	scoreMention     = 1000
	scoreNameInText  = 100
	scoreResource    = 30
	scoreTag         = 20
	scoreDescWordMax = 5
)

// Disclose 按查询挑技能。
func (c *Catalog) Disclose(q Query, b Budget) (Result, error) {
	excluded := make(map[string]bool, len(q.Exclude))
	for _, e := range q.Exclude {
		excluded[normalizeSkillName(e)] = true
	}
	words := tokenize(q.Text)
	// 点名词与资源路径都是**查询级**的不变量：小写化一次，别在技能循环里重复。
	// 点名归一与技能名/Exclude 共用 normalizeSkillName（TrimSpace + 小写，skillkit#190）。
	mentionLower := normalizeSkillName(q.Mention)
	pathsLower := lowerEach(q.Resources)

	var scored []Scored
	for _, e := range c.skills {
		// lowerName 与 name 同源（New 里都已 TrimSpace），故与 Exclude 归一化后可直比。
		if excluded[e.lowerName] {
			continue
		}
		score := scoreOf(e, mentionLower, words, pathsLower)
		if score == 0 {
			continue
		}
		// 出口侧深拷贝：Scored 是宿主可见的披露出口，不得与目录共享切片。
		scored = append(scored, Scored{Skill: cloneSkill(e.skill), Score: score})
	}
	slices.SortStableFunc(scored, func(a, b Scored) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		return strings.Compare(a.Skill.Name, b.Skill.Name)
	})

	res := Result{Scored: scored}
	if len(scored) == 0 {
		switch {
		case len(c.skills) == 0:
			res.Reason = "目录为空（没有已登记的技能）——空结果不代表「模型不知道有这个能力」"
		case allExcluded(c, excluded):
			res.Reason = "目录内技能都已被 Exclude 排除（此前已披露过）——不是「没有这个能力」"
		case len(words) == 0 && mentionLower == "" && len(pathsLower) == 0:
			// 「无相关度信号」与「确无此技能」必须分开：前者是查询没给可检索的输入
			// （或只给了标点），宿主不能据此判断目录里缺能力。
			res.Reason = "查询无相关度信号（点名/描述词/资源路径均为空）——空结果只说明没有可打分的输入，不代表目录里没有该技能"
		default:
			res.Reason = "没有技能命中本次查询（点名/描述/资源三项都没匹配）——" +
				"宿主应据此判断要不要回退到全量披露，而不是当成「没有这个能力」"
		}
		return res, nil
	}

	picked := scored
	if b.Max > 0 && len(picked) > b.Max {
		picked = picked[:b.Max]
		res.Truncated = true
		res.Reason = "候选数超过 Max"
	}
	if b.MaxBytes > 0 {
		kept := make([]Scored, 0, len(picked))
		used := 0
		omitted := 0
		minCost := -1
		for _, sc := range picked {
			n := MetadataBytes(sc.Skill)
			if minCost < 0 || n < minCost {
				minCost = n
			}
			if used+n > b.MaxBytes {
				// 跳过这条，继续看后面的候选：first-fit + break 会让「排序靠前的一条太大」
				// 连带丢掉后面明明放得下的小候选，预算越紧浪费越大（issue #292）。
				omitted++
				continue
			}
			used += n
			kept = append(kept, sc)
		}
		picked = kept
		if omitted > 0 {
			res.Truncated = true
			var reason string
			if len(kept) == 0 {
				// 与「候选过大被跳过」区分：这次是预算相对最小候选仍太小。
				reason = fmt.Sprintf("预算太小：MaxBytes=%d 小于最小候选的元数据 %d 字节，一条都放不下", b.MaxBytes, minCost)
			} else {
				reason = fmt.Sprintf("候选过大：跳过 %d 条超出 MaxBytes 的元数据（已用 %d/%d 字节）", omitted, used, b.MaxBytes)
			}
			if res.Reason == "" {
				res.Reason = reason
			} else {
				res.Reason += "；" + reason
			}
		}
	}
	for _, sc := range picked {
		// 第二个出口也拷一次：Skills 与 Scored 是宿主会各自改写的两份视图，
		// 彼此之间也不共享（副本口径「全覆盖」）。
		res.Skills = append(res.Skills, cloneSkill(sc.Skill))
	}
	return res, nil
}

// allExcluded 目录内技能是否全部被 Exclude 排除（用于区分空结果的两种原因）。
func allExcluded(c *Catalog, excluded map[string]bool) bool {
	if len(c.skills) == 0 {
		return false
	}
	for _, e := range c.skills {
		if !excluded[e.lowerName] {
			return false
		}
	}
	return true
}
