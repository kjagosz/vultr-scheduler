package ui

import (
	"embed"
	"github.com/kjagosz/vultr-scheduler/internal/domain"
	"html/template"
	"path/filepath"
)

//go:embed templates/index.html
var FS embed.FS

var tmplFuncMap = template.FuncMap{
	"json": func(v interface{}) string {
		return domain.JSONMarshal(v)
	},
}

// ParseTemplates parses embedded templates using provided FuncMap.
func ParseTemplates() (*template.Template, error) {
	name := filepath.Base("templates/index.html")
	t := template.New(name).Funcs(tmplFuncMap)
	return t.ParseFS(FS, "templates/index.html")
}
