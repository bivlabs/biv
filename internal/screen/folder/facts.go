package folder

import (
	"os"
	"path/filepath"
	"strings"
)

type Kind uint8

const (
	Mixed Kind = iota
	Web
	Photos
	Docs
)

type Facts struct {
	Known       bool
	Files, Dirs int
	Kind        Kind
	KindFiles   int
	Images      bool
}

func (f Facts) Empty() bool { return f.Known && f.Files == 0 && f.Dirs == 0 }

func Scan(path string) Facts {
	entries, err := os.ReadDir(path)
	if err != nil {
		return Facts{}
	}
	f := Facts{Known: true}
	var marker bool
	var counts [4]int
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" || name == "__pycache__" {
			continue
		}
		if entry.IsDir() {
			f.Dirs++
			continue
		}
		f.Files++
		switch strings.ToLower(name) {
		case "package.json", "go.mod", "cargo.toml", "pyproject.toml":
			marker = true
		}
		counts[fileKind(name)]++
	}
	f.Images = counts[Photos] > 0
	switch {
	case marker, counts[Web] > 0 && counts[Web]+counts[Photos] == f.Files, 2*counts[Web] > f.Files:
		f.Kind = Web
	case 2*counts[Photos] > f.Files:
		f.Kind, f.KindFiles = Photos, counts[Photos]
	case 2*counts[Docs] > f.Files:
		f.Kind, f.KindFiles = Docs, counts[Docs]
	}
	return f
}

func fileKind(name string) Kind {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".css", ".js", ".ts", ".tsx", ".jsx", ".vue", ".svelte", ".go", ".py", ".rs", ".rb", ".java", ".swift", ".kt":
		return Web
	case ".jpg", ".jpeg", ".png", ".heic", ".webp", ".gif", ".svg", ".raw", ".dng", ".tiff", ".avif":
		return Photos
	case ".xlsx", ".xls", ".csv", ".tsv", ".pdf", ".docx", ".doc", ".hwp", ".hwpx", ".pptx", ".md", ".txt", ".rtf", ".numbers", ".pages":
		return Docs
	default:
		return Mixed
	}
}
