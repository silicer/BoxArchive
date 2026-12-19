# Third-Party Notices

## ba-frontend-style geometric background and UI assets
Assets under `assets/background/` (`Scenario_Bg.png`, `UITex_BGPoliLight_1.png`,
`UITex_BGPoliLight_4.png`, `Image_AngleBtn_Deco.png`, `Popup_Img_Deco_1.png`,
`Popup_Img_Deco_2.png`, `Common_Top_Menu_Bg.png`, `Common_Icon_Close.png`) are
sourced from the `ba-frontend-style` skill (v3.3.3):

MIT License

Copyright (c) 2026 Tommhy0

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

---

## Brand Title Logo Generator Algorithm & Halo/Cross Overlays
`assets/brand-logo.png` is generated using an adaptation of `nulla2011/bluearchive-logo`
(`halo.png` and `cross.png` compositing geometry):

MIT License

Copyright (c) 2023 nulla

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

---

## Twemoji Mozilla (`mozilla/twemoji-colr` v0.7.0)
When built for Windows and Linux after running `go run ./cmd/genassets -fonts-only`,
BoxArchive embeds `Twemoji.Mozilla.ttf` (`v0.7.0`, COLR v0/CPAL v0) to provide
country flag and color emoji rendering where the OS emoji font lacks flag glyphs:

- Source: https://github.com/mozilla/twemoji-colr/releases/tag/v0.7.0
- Font build tooling & packaging: Apache License, Version 2.0
- Twemoji emoji artwork: Creative Commons Attribution 4.0 International (CC-BY 4.0),
  Copyright (c) Twitter, Inc. and other contributors (https://github.com/twitter/twemoji)
