// Package webui 把网页模板与静态资源内嵌进 Go 二进制。
//
// 不需要 Node/npm：页面是服务端模板 + 原生 JS，单二进制即可部署。
package webui

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static/*
var staticFS embed.FS

// Templates 解析全部页面模板。
func Templates() (*template.Template, error) {
	return template.ParseFS(templatesFS, "templates/*.html")
}

// Static 返回 /static/ 下的资源。
func Static() http.Handler {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return http.NotFoundHandler()
	}
	return http.StripPrefix("/static/", http.FileServer(http.FS(sub)))
}
