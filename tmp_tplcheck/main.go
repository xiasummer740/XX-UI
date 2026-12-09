package main

// 临时模板校验：把 web/html 下所有模板解析一遍，再试执行 inbounds.html。
// 用法：go run ./tmp_tplcheck
import (
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"strings"
)

func main() {
	funcMap := template.FuncMap{"i18n": func(key string, params ...string) string { return key }}
	t := template.New("").Funcs(funcMap)
	fsys := os.DirFS("web")
	fail := 0
	_ = fs.WalkDir(fsys, "html", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		nt, e := t.ParseFS(fsys, path+"/*.html")
		if e != nil {
			// 目录下没有直接放 html（settings 之类都是子目录），跟 web.go 一样忽略
			if !strings.Contains(e.Error(), "matches no files") {
				fmt.Println("PARSE-ERR", path, ":", e)
				fail++
			}
			return nil
		}
		t = nt
		return nil
	})
	if t.Lookup("inbounds.html") == nil {
		fmt.Println("MISSING: inbounds.html")
		fail++
	}
	data := map[string]interface{}{
		"title": "t", "host": "127.0.0.1", "request_uri": "/dmud/panel/inbounds",
		"base_path": "/dmud/", "cur_ver": "2.82.1",
	}
	if err := t.Lookup("inbounds.html").Execute(io.Discard, data); err != nil {
		fmt.Println("EXEC-ERR inbounds.html:", err)
	}
	if fail > 0 {
		os.Exit(1)
	}
	fmt.Println("templates ok")
}
