//go:build ignore

package fixtures

import "html/template"

func page(name string) {
	// ruleid: go-html-from-a-variable
	_ = template.HTML("<p>" + name + "</p>")
	// ruleid: go-html-from-a-variable
	_ = template.HTML(name)
	// ok: go-html-from-a-variable
	_ = template.HTML("<p>fixed</p>")
}
