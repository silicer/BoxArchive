//go:build darwin

package assets

// EmojiFontFileName is the expected filename under assets/fonts/.
const EmojiFontFileName = "TwemojiMozilla.ttf"

// EmojiFontTTF returns nil on macOS because Apple Color Emoji natively
// supports all country flags with zero extra binary size.
func EmojiFontTTF() []byte {
	return nil
}
