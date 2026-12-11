package main

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// glueCrawlFile is one object a crawl classified, at its folders below the
// include path.
type glueCrawlFile struct {
	Bucket  string
	Key     string
	Folders []string
	Name    string
	Class   glueClassification
}

type glueCrawlNode struct {
	Folders  []string
	Files    []*glueCrawlFile
	Children []*glueCrawlNode
}

func (n *glueCrawlNode) child(name string) *glueCrawlNode {
	for _, c := range n.Children {
		if c.Folders[len(c.Folders)-1] == name {
			return c
		}
	}
	c := &glueCrawlNode{Folders: append(slices.Clone(n.Folders), name)}
	n.Children = append(n.Children, c)
	return c
}

func (n *glueCrawlNode) subtree() []*glueCrawlFile {
	files := slices.Clone(n.Files)
	for _, c := range n.Children {
		files = append(files, c.subtree()...)
	}
	return files
}

// glueCrawlTable is a table a crawl detected: its location, merged schema and
// partitions.
type glueCrawlTable struct {
	Name          string
	Location      string
	Class         glueClassification
	Objects       int
	PartitionKeys []string
	Partitions    []glueCrawlPartition
}

type glueCrawlPartition struct {
	Values   []string
	Location string
	Class    glueClassification
}

// glueCrawlGrouping is the part of a crawler's Configuration that shapes
// tables: TableGroupingPolicy and TableLevelConfiguration.
type glueCrawlGrouping struct {
	CombineCompatibleSchemas bool
	TableLevel               int
}

// glueGroupTables groups an include path's files into tables as the vendored
// glue-add-crawler page describes: when the schemas below a folder are
// compatible and mostly similar, the folder is one table and the folders
// below it are its partitions; otherwise each child folder is a candidate
// table root of its own, and each file beside child folders is a table.
func glueGroupTables(bucket string, prefixFolders []string, files []*glueCrawlFile, grouping glueCrawlGrouping) []glueCrawlTable {
	root := &glueCrawlNode{}
	for _, f := range files {
		node := root
		for _, folder := range f.Folders {
			node = node.child(folder)
		}
		node.Files = append(node.Files, f)
	}
	g := glueGrouper{bucket: bucket, prefix: prefixFolders, grouping: grouping}
	g.group(root)
	return g.tables
}

type glueGrouper struct {
	bucket   string
	prefix   []string
	grouping glueCrawlGrouping
	tables   []glueCrawlTable
}

// level is a node's absolute level, the bucket being level 1, as the vendored
// glue-crawler-table-level page counts it.
func (g *glueGrouper) level(n *glueCrawlNode) int {
	return 1 + len(g.prefix) + len(n.Folders)
}

func (g *glueGrouper) group(n *glueCrawlNode) {
	if len(n.Files) == 0 && len(n.Children) == 0 {
		return
	}
	if level := g.grouping.TableLevel; level > 0 {
		if g.level(n) >= level || len(n.Children) == 0 {
			g.table(n)
			return
		}
	} else if g.mergeable(n) {
		g.table(n)
		return
	}
	for _, f := range n.Files {
		g.fileTable(n, f)
	}
	for _, c := range n.Children {
		g.group(c)
	}
}

// mergeable reports whether a folder is one table: its files sit at one depth
// below it, share a format, and, unless the crawler combines compatible
// schemas, most of them have a schema similar to the first's.
func (g *glueGrouper) mergeable(n *glueCrawlNode) bool {
	files := n.subtree()
	if len(files) == 0 {
		return false
	}
	depth := len(files[0].Folders) - len(n.Folders)
	similar := 0
	for _, f := range files {
		if len(f.Folders)-len(n.Folders) != depth || !glueCompatible(files[0].Class, f.Class) {
			return false
		}
		if glueSimilar(files[0].Class, f.Class) {
			similar++
		}
	}
	return g.grouping.CombineCompatibleSchemas || similar*2 > len(files)
}

func glueCompatible(a, b glueClassification) bool {
	return a.Classification == b.Classification && a.Compression == b.Compression &&
		a.Delimiter == b.Delimiter && a.Header == b.Header && a.Array == b.Array
}

// glueSimilar reports whether two schemas share at least half the columns
// they hold between them.
func glueSimilar(a, b glueClassification) bool {
	names := map[string]int{}
	for _, c := range a.Columns {
		names[c.Name] |= 1
	}
	for _, c := range b.Columns {
		names[c.Name] |= 2
	}
	if len(names) == 0 {
		return true
	}
	shared := 0
	for _, in := range names {
		if in == 3 {
			shared++
		}
	}
	return shared*2 >= len(names)
}

func (g *glueGrouper) location(folders []string) string {
	path := append(slices.Clone(g.prefix), folders...)
	if len(path) == 0 {
		return "s3://" + g.bucket + "/"
	}
	return "s3://" + g.bucket + "/" + strings.Join(path, "/") + "/"
}

func (g *glueGrouper) name(folders []string) string {
	path := append(slices.Clone(g.prefix), folders...)
	if len(path) == 0 {
		return glueCrawlTableName(g.bucket)
	}
	return glueCrawlTableName(path[len(path)-1])
}

func (g *glueGrouper) table(n *glueCrawlNode) {
	files := n.subtree()
	t := glueCrawlTable{Name: g.name(n.Folders), Location: g.location(n.Folders), Objects: len(files)}
	t.Class = glueMergeClasses(files)
	depth := len(files[0].Folders) - len(n.Folders)
	for level := range depth {
		t.PartitionKeys = append(t.PartitionKeys, glueCrawlPartitionKey(files, len(n.Folders)+level, level))
	}
	byLocation := map[string]int{}
	for _, f := range files {
		below := f.Folders[len(n.Folders):]
		if len(below) == 0 {
			continue
		}
		location := g.location(f.Folders)
		i, ok := byLocation[location]
		if !ok {
			values := make([]string, len(below))
			for level, folder := range below {
				if k, v, isKV := strings.Cut(folder, "="); isKV && glueCrawlTableName(k) == t.PartitionKeys[level] {
					values[level] = v
				} else {
					values[level] = folder
				}
			}
			i = len(t.Partitions)
			byLocation[location] = i
			t.Partitions = append(t.Partitions, glueCrawlPartition{Values: values, Location: location})
		}
		t.Partitions[i].Class = glueMergeClasses([]*glueCrawlFile{{Class: t.Partitions[i].Class}, f})
	}
	g.tables = append(g.tables, t)
}

// glueCrawlPartitionKey names the partition column at a folder depth: the key of
// key=value folders when every folder at that depth names the same key,
// partition_N otherwise.
func glueCrawlPartitionKey(files []*glueCrawlFile, depth, level int) string {
	key := ""
	for _, f := range files {
		k, _, ok := strings.Cut(f.Folders[depth], "=")
		if !ok || (key != "" && k != key) {
			return "partition_" + strconv.Itoa(level)
		}
		key = k
	}
	return glueCrawlTableName(key)
}

func (g *glueGrouper) fileTable(n *glueCrawlNode, f *glueCrawlFile) {
	g.tables = append(g.tables, glueCrawlTable{
		Name:     glueCrawlTableName(f.Name),
		Location: "s3://" + g.bucket + "/" + f.Key,
		Class:    f.Class,
		Objects:  1,
	})
}

// glueMergeClasses merges the files' schemas into one, in the order the
// columns first appear, and totals their records and sizes.
func glueMergeClasses(files []*glueCrawlFile) glueClassification {
	var out glueClassification
	for i, f := range files {
		if i == 0 || out.Classification == "" {
			cols := out.Columns
			records, size := out.Records, out.Size
			out = f.Class
			out.Columns = slices.Clone(cols)
			out.Records, out.Size = records, size
		}
		for _, c := range f.Class.Columns {
			j := slices.IndexFunc(out.Columns, func(d glueCrawlColumn) bool { return d.Name == c.Name })
			if j < 0 {
				out.Columns = append(out.Columns, c)
				continue
			}
			out.Columns[j].Type = glueMergeColumnType(out.Columns[j].Type, c.Type)
		}
		out.Records += f.Class.Records
		out.Size += f.Class.Size
	}
	return out
}

func glueMergeColumnType(a, b string) string {
	if a == b {
		return a
	}
	rank := map[string]int{"int": 1, "bigint": 2, "double": 3}
	if rank[a] > 0 && rank[b] > 0 {
		if rank[a] > rank[b] {
			return a
		}
		return b
	}
	return "string"
}

var glueTableNameInvalid = regexp.MustCompile(`[^a-z0-9_]`)

// glueCrawlTableName follows the vendored glue-add-crawler page's naming
// rules: alphanumeric characters and underscores only, lowercase as the Data
// Catalog stores names.
func glueCrawlTableName(s string) string {
	return glueTableNameInvalid.ReplaceAllString(strings.ToLower(s), "_")
}

// glueNameTables applies the crawler's table prefix, truncates each name to
// 128 characters, and adds a hash suffix to a name another table of the
// crawl already took, as the vendored glue-add-crawler page says.
func glueNameTables(tables []glueCrawlTable, prefix string) {
	taken := map[string]bool{}
	for i := range tables {
		name := prefix + tables[i].Name
		if len(name) > 128 {
			name = name[:128]
		}
		if taken[name] {
			sum := sha256.Sum256([]byte(tables[i].Location))
			suffix := "_" + hex.EncodeToString(sum[:])[:8]
			if len(name)+len(suffix) > 128 {
				name = name[:128-len(suffix)]
			}
			name += suffix
		}
		taken[name] = true
		tables[i].Name = name
	}
}
