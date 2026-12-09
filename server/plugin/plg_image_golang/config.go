package plg_image_golang

import (
	. "github.com/mickael-kerjean/filestash/server/common"
)

var plugin_enable = func() bool {
	return Config.Get("features.thumbnail.enable_image").Schema(func(f *FormElement) *FormElement {
		if f == nil {
			f = &FormElement{}
		}
		f.Name = "enable_image"
		f.Type = "enable"
		f.Description = "Enable/Disable image thumbnail generation"
		f.Default = true
		return f
	}).Bool()
}
