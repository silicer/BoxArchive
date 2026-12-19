//go:build !darwin

package assets

import (
	"embed"
	"io/fs"
)

// EmojiFontFileName is the expected filename under assets/fonts/.
const EmojiFontFileName = "TwemojiMozilla.ttf"

//go:embed fonts
var emojiFontsFS embed.FS

// EmojiFontTTF returns the embedded Twemoji Mozilla COLR/CPAL TTF bytes when
// fetched before build, or nil if absent (soft embed fallback).
func EmojiFontTTF() []byte {
	data, err := fs.ReadFile(emojiFontsFS, "fonts/"+EmojiFontFileName)
	if err != nil || len(data) == 0 {
		return nil
	}
	return data
}
