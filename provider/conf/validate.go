package conf

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"bit-labs.cn/owl/utils"
	"gopkg.in/yaml.v3"
)

// errNotBlockMapping 表示根节点不是可安全插入的块式映射。
var errNotBlockMapping = errors.New("yaml root is not a block mapping")

// removedKey 记录一个被删除的配置项，用于写进迁移报告。
type removedKey struct {
	path  string
	value string
}

// syncResult 是一次配置同步的结果，供日志与迁移报告使用。
type syncResult struct {
	added      []string     // 从模板补进来的键
	removed    []removedKey // 模板里已不存在、从磁盘删掉的键
	synced     []string     // 注释被改写的键
	conflicted []string     // 结构冲突、需要人工确认的键
	missing    []string     // 无法安全插入的键
}

// ValidateConfigKeys 以嵌入的默认 YAML 为模板，同步磁盘上的配置文件：
//
//   - 模板里有、磁盘没有的键：连同注释按模板位置插入。
//   - 两边都有的键：值保留磁盘内容，注释以模板为准。
//   - 模板里没有、磁盘里有的键：整段删除（含子节点与注释），删前备份并写入迁移报告。
//
// 磁盘上已有的值一律不改。同步结果与磁盘内容一致时不写文件。
func ValidateConfigKeys(providerName, fileName, embeddedContent, confDir string) {
	diskPath := filepath.Join(confDir, fileName)
	diskBytes, err := os.ReadFile(diskPath)
	if err != nil {
		return
	}

	out, res, err := syncYAML([]byte(embeddedContent), diskBytes)
	if err != nil {
		reportMissingMap(providerName, fileName, embeddedContent, diskBytes)
		return
	}

	if bytes.Equal(out, diskBytes) {
		reportMissing(providerName, fileName, res.missing)
		return
	}

	// 有删除先备份：删除不可逆，留一份原文件便于找回被删的值
	if len(res.removed) > 0 {
		backupPath, backupErr := backupConfigFile(confDir, fileName, diskBytes)
		if backupErr != nil {
			utils.PrintLnYellow("[配置检查] ", fileName, ": 备份失败，已跳过本次删除: ", backupErr.Error())
			reportMissing(providerName, fileName, res.missing)
			return
		}
		utils.PrintLnYellow("[配置检查] ", fileName, ": 原文件已备份到 ", backupPath)
	}

	perm := os.FileMode(0644)
	if info, statErr := os.Stat(diskPath); statErr == nil {
		perm = info.Mode().Perm()
	}
	if writeErr := os.WriteFile(diskPath, out, perm); writeErr != nil {
		utils.PrintLnYellow("[配置检查] ", fileName, ": 同步配置失败: ", writeErr.Error())
		reportMissing(providerName, fileName, res.missing)
		return
	}

	for _, key := range res.added {
		utils.PrintLnYellow("[配置检查] ", fileName, ": 已补充配置项 \"", key, "\" (来自 ", providerName, ")")
	}
	for _, key := range res.synced {
		utils.PrintLnYellow("[配置检查] ", fileName, ": 已按模板更新注释 \"", key, "\" (来自 ", providerName, ")")
	}
	for _, item := range res.removed {
		utils.PrintLnYellow("[配置检查] ", fileName, ": 已删除配置项 \"", item.path, "\" (模板中已移除，原值: ", item.value, ")")
	}
	for _, key := range res.conflicted {
		utils.PrintLnYellow("[配置检查] ", fileName, ": 结构不一致，已保留本机值，请人工确认 \"", key, "\" (来自 ", providerName, ")")
	}
	reportMissing(providerName, fileName, res.missing)

	// 只有确实删掉了配置项才写报告；没有删除时不创建、也不改动该文件
	if len(res.removed) > 0 {
		if reportErr := appendMigrationReport(confDir, providerName, fileName, res.removed); reportErr != nil {
			utils.PrintLnYellow("[配置检查] ", fileName, ": 写迁移报告失败: ", reportErr.Error())
		} else {
			utils.PrintLnYellow("[配置检查] ", fileName, ": 被删配置项已记录到 CONFIG_MIGRATION.md")
		}
	}
}

func reportMissing(providerName, fileName string, missing []string) {
	for _, key := range missing {
		utils.PrintLnYellow("[配置检查] ", fileName, ": 缺少配置项 \"", key, "\" (来自 ", providerName, ")")
	}
}

// supplementYAML 保留原有入口：只返回补进来的键与无法插入的键。
// 语义已扩展为完整同步（含删除与注释同步），供既有测试与调用方复用。
func supplementYAML(embedded, disk []byte) (out []byte, added, missing []string, err error) {
	out, res, err := syncYAML(embedded, disk)
	if err != nil {
		return nil, nil, nil, err
	}
	return out, res.added, res.missing, nil
}

// syncYAML 以 embedded 为模板同步 disk，返回新内容与同步结果。
func syncYAML(embedded, disk []byte) ([]byte, syncResult, error) {
	var res syncResult

	embDoc, err := parseYAMLDoc(embedded)
	if err != nil {
		return nil, res, err
	}
	diskDoc, err := parseYAMLDoc(disk)
	if err != nil {
		return nil, res, err
	}
	embRoot, ok := blockMappingRoot(embDoc)
	if !ok {
		return nil, res, errNotBlockMapping
	}
	diskRoot, ok := blockMappingRoot(diskDoc)
	if !ok {
		return nil, res, errNotBlockMapping
	}

	lines, _, _ := yamlLines(disk)
	st := &syncState{lines: lines, result: &res}
	syncMapping(st, diskRoot, embRoot, "", 1, mappingIndent(diskDoc), 0)
	if len(st.patches) == 0 {
		return disk, res, nil
	}
	return applyPatches(disk, st.patches), res, nil
}

func parseYAMLDoc(src []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 {
		return nil, errors.New("empty yaml document")
	}
	return &doc, nil
}

func blockMappingRoot(doc *yaml.Node) (*yaml.Node, bool) {
	if doc == nil {
		return nil, false
	}
	n := doc
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return nil, false
		}
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode || n.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	return n, true
}

// yamlPatch 是对原文行的一段替换。toLine == fromLine-1 表示纯插入。
type yamlPatch struct {
	fromLine int // 1-based，含
	toLine   int // 1-based，含
	order    int
	lines    []string
}

type syncState struct {
	lines   []string
	patches []yamlPatch
	order   int
	result  *syncResult
}

// syncMapping 同步一层映射：
// 1. 删掉模板里没有的键；2. 补上模板里有、磁盘没有的键；3. 同步注释并递归子映射。
func syncMapping(st *syncState, dest, src *yaml.Node, prefix string, column, indent, parentLine int) {
	if dest == nil || src == nil || dest.Kind != yaml.MappingNode || src.Kind != yaml.MappingNode {
		return
	}
	if dest.Style&yaml.FlowStyle != 0 {
		// 流式映射无法安全改写，只报告缺键
		st.result.missing = append(st.result.missing, missingInside(dest, src, prefix)...)
		return
	}

	removeExtraKeys(st, dest, src, prefix)
	addMissingKeys(st, dest, src, prefix, column, indent, parentLine)
	syncExistingKeys(st, dest, src, prefix, indent)
}

// removeExtraKeys 删除磁盘上模板里已不存在的键（整段，含注释与子节点）。
func removeExtraKeys(st *syncState, dest, src *yaml.Node, prefix string) {
	for i := 0; i+1 < len(dest.Content); i += 2 {
		keyNode := dest.Content[i]
		if indexOfKey(src, keyNode.Value) >= 0 {
			continue
		}
		keyLine := keyNode.Line
		if keyLine < 1 || keyLine > len(st.lines) {
			continue
		}
		start := blockStartLine(st.lines, keyLine)
		end := blockEndLine(st.lines, keyNode, dest.Content[i+1])
		if end < keyLine {
			end = keyLine
		}
		// 前后都是空行时顺带吃掉后面那行，避免留下连续空行
		if end < len(st.lines) && strings.TrimSpace(st.lines[end]) == "" &&
			start > 1 && strings.TrimSpace(st.lines[start-2]) == "" {
			end++
		}
		st.order++
		st.patches = append(st.patches, yamlPatch{fromLine: start, toLine: end, order: st.order})
		st.result.removed = append(st.result.removed, removedKey{
			path:  joinPath(prefix, keyNode.Value),
			value: describeNode(dest.Content[i+1]),
		})
	}
}

// describeNode 用可读文本描述被删的节点，便于在报告里核对。
func describeNode(n *yaml.Node) string {
	if n == nil {
		return "空值"
	}
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		return "整个配置段"
	default:
		if n.Value == "" {
			return "空值"
		}
		return n.Value
	}
}

// addMissingKeys 按模板顺序把磁盘上缺失的键补进去，连同模板里的注释。
func addMissingKeys(st *syncState, dest, src *yaml.Node, prefix string, column, indent, parentLine int) {
	for i := 0; i+1 < len(src.Content); i += 2 {
		keyNode := src.Content[i]
		valNode := src.Content[i+1]
		if keyNode.Value == "<<" {
			continue
		}
		path := joinPath(prefix, keyNode.Value)
		if indexOfKey(dest, keyNode.Value) >= 0 {
			continue
		}
		col := keyColumn(dest, column)
		text, renderErr := renderKV(keyNode, valNode, col, indent)
		if renderErr != nil {
			st.result.missing = append(st.result.missing, path)
			continue
		}
		// renderKV 用 yaml 编码器渲染，键自带的注释已经包含在输出里，不要再拼一次
		parts := splitSnippet(text)
		if len(parts) == 0 {
			st.result.missing = append(st.result.missing, path)
			continue
		}
		at := insertionAt(st.lines, dest, src, i, parentLine)
		st.order++
		st.patches = append(st.patches, yamlPatch{fromLine: at, toLine: at - 1, order: st.order, lines: parts})
		st.result.added = append(st.result.added, path)
	}
}

// syncExistingKeys 处理两边都有的键：结构一致时同步注释并递归；结构冲突时保留磁盘值并告警。
func syncExistingKeys(st *syncState, dest, src *yaml.Node, prefix string, indent int) {
	for i := 0; i+1 < len(src.Content); i += 2 {
		keyNode := src.Content[i]
		valNode := src.Content[i+1]
		if keyNode.Value == "<<" {
			continue
		}
		di := indexOfKey(dest, keyNode.Value)
		if di < 0 {
			continue
		}
		destKey := dest.Content[di]
		destVal := dest.Content[di+1]
		path := joinPath(prefix, keyNode.Value)

		srcIsMap := valNode.Kind == yaml.MappingNode
		destIsMap := destVal.Kind == yaml.MappingNode
		if srcIsMap != destIsMap {
			// 模板要求映射、磁盘是标量（或反过来）：保留本机值，不擅自改结构
			st.result.conflicted = append(st.result.conflicted, path)
			continue
		}

		syncHeadComment(st, destKey, keyNode, path)

		if srcIsMap {
			if destVal.Style&yaml.FlowStyle != 0 {
				st.result.missing = append(st.result.missing, missingInside(destVal, valNode, path)...)
				continue
			}
			parentCol := destKey.Column
			if parentCol < 1 {
				parentCol = 1
			}
			syncMapping(st, destVal, valNode, path, keyColumn(destVal, parentCol+indent), indent, destKey.Line)
			continue
		}

		syncLineComment(st, destKey, valNode, destVal, path)
	}
}

// syncHeadComment 让磁盘上键的注释块与模板一致。模板没有注释时删掉磁盘那段。
func syncHeadComment(st *syncState, destKey, srcKey *yaml.Node, path string) {
	keyLine := destKey.Line
	if keyLine < 1 || keyLine > len(st.lines) {
		return
	}
	start, have := diskHeadComment(st.lines, keyLine)
	want := normalizeCommentText(srcKey.HeadComment)
	if commentLinesEqual(have, want) {
		return
	}
	rendered := renderHeadComment(nodeIndent(st.lines, destKey), srcKey.HeadComment)
	st.order++
	st.patches = append(st.patches, yamlPatch{
		fromLine: start,
		toLine:   keyLine - 1,
		order:    st.order,
		lines:    rendered,
	})
	st.result.synced = append(st.result.synced, path)
}

// syncLineComment 同步值所在行的行尾注释；只处理单行标量，其余情况不动。
func syncLineComment(st *syncState, destKey, srcVal, destVal *yaml.Node, path string) {
	if !isSingleLineScalar(srcVal) || !isSingleLineScalar(destVal) {
		return
	}
	if destKey.Line < 1 || destKey.Line > len(st.lines) || destVal.Line != destKey.Line {
		return
	}
	if srcVal.LineComment == destVal.LineComment {
		return
	}
	line := st.lines[destKey.Line-1]
	code := splitLineComment(line, destKey.Column)
	next := code
	// yaml 解析出的 LineComment 已经带 "#"，直接接在值后面即可
	if comment := strings.TrimSpace(srcVal.LineComment); comment != "" {
		if !strings.HasPrefix(comment, "#") {
			comment = "# " + comment
		}
		next = code + " " + comment
	}
	if next == strings.TrimRight(line, " \t") {
		return
	}
	st.order++
	st.patches = append(st.patches, yamlPatch{
		fromLine: destKey.Line,
		toLine:   destKey.Line,
		order:    st.order,
		lines:    []string{next},
	})
	st.result.synced = append(st.result.synced, path)
}

func isSingleLineScalar(n *yaml.Node) bool {
	if n == nil || n.Kind != yaml.ScalarNode {
		return false
	}
	return n.Style != yaml.LiteralStyle && n.Style != yaml.FoldedStyle
}

// diskHeadComment 返回紧邻 keyLine 的注释块起点（1-based）与规范化后的文本。
func diskHeadComment(lines []string, keyLine int) (int, []string) {
	start := keyLine
	for start > 1 {
		prev := strings.TrimSpace(lines[start-2])
		if !strings.HasPrefix(prev, "#") {
			break
		}
		start--
	}
	if start == keyLine {
		return keyLine, nil
	}
	out := make([]string, 0, keyLine-start)
	for i := start; i < keyLine; i++ {
		out = append(out, normalizeCommentLine(lines[i-1]))
	}
	return start, out
}

// normalizeCommentLine 去掉注释行的缩进、井号与一个前导空格，便于与 yaml 解析出的注释比较。
func normalizeCommentLine(line string) string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "#")
	return strings.TrimPrefix(line, " ")
}

// normalizeCommentText 把 yaml 节点的注释文本拆成规范化行（去掉井号与前导空格），
// 便于与磁盘上的注释行做等价比较。
func normalizeCommentText(text string) []string {
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	out := make([]string, 0, strings.Count(text, "\n")+1)
	for _, line := range strings.Split(text, "\n") {
		out = append(out, normalizeCommentLine(line))
	}
	return out
}

func commentLinesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimRight(a[i], " \t") != strings.TrimRight(b[i], " \t") {
			return false
		}
	}
	return true
}

// renderHeadComment 把注释文本渲染成带缩进的 # 行。
// yaml 解析出的 HeadComment 保留了 "#" 前缀；没有前缀时补上，保证输出始终是合法注释。
func renderHeadComment(indent int, head string) []string {
	text := strings.TrimRight(strings.ReplaceAll(head, "\r\n", "\n"), "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	pad := ""
	if indent > 0 {
		pad = strings.Repeat(" ", indent)
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		line = strings.TrimLeft(line, " \t")
		if line == "" {
			out = append(out, pad+"#")
			continue
		}
		if !strings.HasPrefix(line, "#") {
			line = "# " + line
		}
		out = append(out, pad+line)
	}
	return out
}

// splitLineComment 从 valueColumn 开始扫描，返回去掉行尾注释后的代码部分。
func splitLineComment(line string, valueColumn int) string {
	start := valueColumn - 1
	if start < 0 {
		start = 0
	}
	inSingle, inDouble := false, false
	for i := start; i < len(line); i++ {
		c := line[i]
		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
			}
		case inDouble:
			if c == '\\' {
				i++
			} else if c == '"' {
				inDouble = false
			}
		default:
			switch c {
			case '\'':
				inSingle = true
			case '"':
				inDouble = true
			case '#':
				if i > 0 && (line[i-1] == ' ' || line[i-1] == '\t') {
					return strings.TrimRight(line[:i], " \t")
				}
			}
		}
	}
	return strings.TrimRight(line, " \t")
}

// missingInside 列出 dest 里放不进去的 src 键。父键已经存在、但值不是块式映射时用它。
func missingInside(dest, src *yaml.Node, prefix string) []string {
	if src == nil || src.Kind != yaml.MappingNode {
		if prefix == "" {
			return nil
		}
		return []string{prefix}
	}
	var out []string
	for i := 0; i+1 < len(src.Content); i += 2 {
		keyNode := src.Content[i]
		valNode := src.Content[i+1]
		if keyNode.Value == "<<" {
			continue
		}
		path := joinPath(prefix, keyNode.Value)
		di := -1
		if dest != nil && dest.Kind == yaml.MappingNode {
			di = indexOfKey(dest, keyNode.Value)
		}
		if di < 0 {
			out = append(out, path)
			continue
		}
		if valNode.Kind == yaml.MappingNode {
			out = append(out, missingInside(dest.Content[di+1], valNode, path)...)
		}
	}
	return out
}

func insertionAt(lines []string, dest, src *yaml.Node, srcKeyIndex, parentLine int) int {
	for j := srcKeyIndex - 2; j >= 0; j -= 2 {
		di := indexOfKey(dest, src.Content[j].Value)
		if di < 0 {
			continue
		}
		end := blockEndLine(lines, dest.Content[di], dest.Content[di+1])
		if end >= 1 {
			return end + 1
		}
	}
	for j := srcKeyIndex + 2; j+1 < len(src.Content); j += 2 {
		di := indexOfKey(dest, src.Content[j].Value)
		if di < 0 {
			continue
		}
		if line := dest.Content[di].Line; line >= 1 {
			return blockStartLine(lines, line)
		}
	}
	if len(dest.Content) >= 2 {
		last := len(dest.Content) - 2
		end := blockEndLine(lines, dest.Content[last], dest.Content[last+1])
		if end >= 1 {
			return end + 1
		}
	}
	if parentLine >= 1 {
		return parentLine + 1
	}
	return len(lines) + 1
}

func blockStartLine(lines []string, keyLine int) int {
	start := keyLine
	for start > 1 {
		prev := lines[start-2]
		if strings.TrimSpace(prev) == "" {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(prev), "#") {
			start--
			continue
		}
		break
	}
	return start
}

func blockEndLine(lines []string, key, val *yaml.Node) int {
	end := 0
	keyIndent := 0
	if key != nil {
		end = key.Line
		keyIndent = nodeIndent(lines, key)
	}
	if val != nil {
		if next := valueEndLine(lines, val, keyIndent); next > end {
			end = next
		}
	}
	end = consumeFoot(lines, end, key)
	end = consumeFoot(lines, end, val)
	return end
}

func valueEndLine(lines []string, n *yaml.Node, keyIndent int) int {
	if n == nil {
		return 0
	}
	end := n.Line
	switch n.Kind {
	case yaml.ScalarNode:
		if next := scalarEndLine(lines, n.Line, keyIndent); next > end {
			end = next
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if next := blockEndLine(lines, n.Content[i], n.Content[i+1]); next > end {
				end = next
			}
		}
	case yaml.SequenceNode:
		for _, item := range n.Content {
			itemIndent := nodeIndent(lines, item)
			if item.Kind == yaml.ScalarNode || item.Kind == yaml.AliasNode {
				itemIndent = lineIndent(lines, item.Line)
			}
			if next := valueEndLine(lines, item, itemIndent); next > end {
				end = next
			}
		}
	case yaml.AliasNode:
		if n.Alias != nil {
			if next := valueEndLine(lines, n.Alias, keyIndent); next > end {
				end = next
			}
		}
	}
	return end
}

// scalarEndLine 把字面量块、折叠块以及缩进续行算进标量结尾。
func scalarEndLine(lines []string, startLine, keyIndent int) int {
	if startLine < 1 {
		return 0
	}
	end := startLine
	for i := startLine; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			if !moreIndentedAhead(lines, i+1, keyIndent) {
				break
			}
			end = i + 1
			continue
		}
		if indentOf(line) > keyIndent {
			end = i + 1
			continue
		}
		break
	}
	return end
}

func moreIndentedAhead(lines []string, from, keyIndent int) bool {
	for i := from; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			continue
		}
		return indentOf(line) > keyIndent
	}
	return false
}

func consumeFoot(lines []string, end int, n *yaml.Node) int {
	if n == nil || end < 1 {
		return end
	}
	need := commentLineCount(n.FootComment)
	for i := 0; i < need; i++ {
		next := end + 1
		if next > len(lines) {
			break
		}
		if !strings.HasPrefix(strings.TrimSpace(lines[next-1]), "#") {
			break
		}
		end = next
	}
	return end
}

func commentLineCount(comment string) int {
	comment = strings.TrimRight(comment, "\n")
	if strings.TrimSpace(comment) == "" {
		return 0
	}
	return strings.Count(comment, "\n") + 1
}

func renderKV(key, val *yaml.Node, column, indent int) (string, error) {
	doc := &yaml.Node{
		Kind:    yaml.MappingNode,
		Content: []*yaml.Node{key, val},
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(indent)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	raw := strings.TrimRight(strings.ReplaceAll(buf.String(), "\r\n", "\n"), "\n")
	if raw == "" {
		return "", errors.New("empty yaml snippet")
	}
	pad := ""
	if column > 1 {
		pad = strings.Repeat(" ", column-1)
	}
	var b strings.Builder
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			b.WriteByte('\n')
			continue
		}
		b.WriteString(pad)
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

func splitSnippet(text string) []string {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func applyPatches(content []byte, patches []yamlPatch) []byte {
	lines, nl, endsWithNL := yamlLines(content)
	sort.SliceStable(patches, func(i, j int) bool {
		if patches[i].fromLine != patches[j].fromLine {
			return patches[i].fromLine > patches[j].fromLine
		}
		return patches[i].order > patches[j].order
	})
	for _, patch := range patches {
		start := patch.fromLine - 1
		end := patch.toLine
		if start < 0 {
			start = 0
		}
		if start > len(lines) {
			start = len(lines)
		}
		if end < start {
			end = start
		}
		if end > len(lines) {
			end = len(lines)
		}
		next := make([]string, 0, len(lines)-(end-start)+len(patch.lines))
		next = append(next, lines[:start]...)
		next = append(next, patch.lines...)
		next = append(next, lines[end:]...)
		lines = next
	}
	out := strings.Join(lines, nl)
	if endsWithNL {
		out += nl
	}
	return []byte(out)
}

func yamlLines(content []byte) (lines []string, nl string, endsWithNL bool) {
	nl = "\n"
	if bytes.Contains(content, []byte("\r\n")) {
		nl = "\r\n"
	}
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	endsWithNL = text == "" || strings.HasSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil, nl, endsWithNL
	}
	return strings.Split(text, "\n"), nl, endsWithNL
}

func mappingIndent(n *yaml.Node) int {
	if d, ok := findIndent(n); ok && d > 0 {
		return d
	}
	return 2
}

func findIndent(n *yaml.Node) (int, bool) {
	if n == nil {
		return 0, false
	}
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range n.Content {
			if d, ok := findIndent(child); ok {
				return d, true
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, val := n.Content[i], n.Content[i+1]
			if val.Kind == yaml.MappingNode && val.Style&yaml.FlowStyle == 0 {
				for j := 0; j+1 < len(val.Content); j += 2 {
					child := val.Content[j]
					if child.Column > key.Column {
						return child.Column - key.Column, true
					}
				}
			}
			if d, ok := findIndent(val); ok {
				return d, true
			}
		}
	}
	return 0, false
}

func keyColumn(mapping *yaml.Node, fallback int) int {
	if mapping != nil {
		for i := 0; i+1 < len(mapping.Content); i += 2 {
			if mapping.Content[i].Column > 0 {
				return mapping.Content[i].Column
			}
		}
	}
	if fallback > 0 {
		return fallback
	}
	return 1
}

func indexOfKey(mapping *yaml.Node, name string) int {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == name {
			return i
		}
	}
	return -1
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

func nodeIndent(lines []string, n *yaml.Node) int {
	if n == nil {
		return 0
	}
	if n.Column > 0 {
		return n.Column - 1
	}
	return lineIndent(lines, n.Line)
}

func lineIndent(lines []string, line int) int {
	if line < 1 || line > len(lines) {
		return 0
	}
	return indentOf(lines[line-1])
}

func indentOf(line string) int {
	n := 0
	for _, r := range line {
		if r != ' ' && r != '\t' {
			break
		}
		n++
	}
	return n
}

// reportMissingMap 在无法安全改写文件时，沿用原来的缺键告警。
func reportMissingMap(providerName, fileName, embeddedContent string, diskBytes []byte) {
	embeddedMap := make(map[string]any)
	if err := yaml.Unmarshal([]byte(embeddedContent), &embeddedMap); err != nil {
		return
	}
	diskMap := make(map[string]any)
	if err := yaml.Unmarshal(diskBytes, &diskMap); err != nil {
		return
	}

	diskSet := make(map[string]bool)
	for _, p := range collectKeyPaths(diskMap, "") {
		diskSet[p] = true
	}
	var missing []string
	for _, p := range collectKeyPaths(embeddedMap, "") {
		if !diskSet[p] {
			missing = append(missing, p)
		}
	}
	for _, key := range filterDeepestOnly(missing) {
		reportMissing(providerName, fileName, []string{key})
	}
}

// collectKeyPaths recursively collects dot-separated key paths from a map (and nested maps).
// Values that are not maps (e.g. scalars, slices) are treated as leaves; the path to the key is included.
func collectKeyPaths(m map[string]any, prefix string) []string {
	var paths []string
	for k, v := range m {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		paths = append(paths, path)
		if nested := toMapStringAny(v); nested != nil {
			paths = append(paths, collectKeyPaths(nested, path)...)
		}
	}
	return paths
}

// toMapStringAny converts map[interface{}]interface{} (from yaml) or map[string]any to map[string]any.
func toMapStringAny(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	if m, ok := v.(map[interface{}]interface{}); ok {
		out := make(map[string]any, len(m))
		for k, val := range m {
			if s, ok := k.(string); ok {
				out[s] = val
			}
		}
		return out
	}
	return nil
}

// filterDeepestOnly keeps only paths that are not a strict prefix of any other path in the list.
// So we report the root of each missing subtree (e.g. "server.tls" instead of server.tls.*).
func filterDeepestOnly(paths []string) []string {
	var result []string
	for _, p := range paths {
		isPrefix := false
		for _, q := range paths {
			if p != q && strings.HasPrefix(q, p+".") {
				isPrefix = true
				break
			}
		}
		if !isPrefix {
			result = append(result, p)
		}
	}
	return result
}
