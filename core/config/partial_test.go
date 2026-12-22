package config

import (
	"path"
	"path/filepath"
	"testing"
)

func TestPartialName(t *testing.T) {
	for _, final := range []string{"20261106_140311_f448c168.arw", "20261106_184010_3e94321d.xml"} {
		name := PartialName(final)
		if !IsPartialName(name) {
			t.Errorf("IsPartialName(%q) = false", name)
		}
		if ok, err := path.Match(PartialGlob, name); !ok || err != nil {
			t.Errorf("PartialGlob does not match %q (%v)", name, err)
		}
		if ext := filepath.Ext(name); IsImportable(ext) || IsOutgestExtension(ext) {
			t.Errorf("%q would be picked up by its extension", name)
		}
	}
}

// Anything that could be someone else's file must never look like ours:
// ingest deletes what IsPartialName accepts.
func TestIsPartialName_Strict(t *testing.T) {
	for _, name := range []string{
		"20261106_140311_f448c168.arw",
		"20261106_140311_f448c168.arw.tmp",
		".20261106_140311_f448c168.arw.tmp",
		".framelog-partial-.tmp",
		".framelog-partial-DSC00001.arw.tmp",
		".framelog-partial-20261106_140311_f448c168.arw",
		".framelog-partial-20261106_140311_f448c168.arw.tmp.jpg",
		"x.framelog-partial-20261106_140311_f448c168.arw.tmp",
		".framelog-partial-20261106_140311_F448C168.arw.tmp",
		".framelog-partial-20261106_140311_f448c168.tmp",
	} {
		if IsPartialName(name) {
			t.Errorf("IsPartialName(%q) = true", name)
		}
	}
}
