package desktop

import "github.com/egoist/mygo/ui"

// Minimal 1.5px stroke linear SVG icons parsed once at package init (zero
// per-frame allocation). MyGo's ui.Icon tints them automatically using the
// surrounding TextColor.
var (
	svgBrand = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M4 4L12 12"/><path d="M12 4L4 12"/></svg>`))

	svgSearch = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="7" cy="7" r="4.5"/><path d="M10.5 10.5L14 14"/></svg>`))

	svgClose = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><path d="M4.5 4.5L11.5 11.5"/><path d="M11.5 4.5L4.5 11.5"/></svg>`))

	svgPreview = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="2.5" width="12" height="11" rx="2"/><path d="M10 2.5V13.5"/></svg>`))

	svgSettings = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="8" r="2.2"/><path d="M8 2V3.5M8 12.5V14M2 8H3.5M12.5 8H14M3.75 3.75L4.8 4.8M11.2 11.2L12.25 12.25M12.25 3.75L11.2 4.8M4.8 11.2L3.75 12.25"/></svg>`))

	svgFolder = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2 4.5C2 3.7 2.7 3 3.5 3H6.3L7.8 4.5H12.5C13.3 4.5 14 5.2 14 6V11.5C14 12.3 13.3 13 12.5 13H3.5C2.7 13 2 12.3 2 11.5V4.5Z"/></svg>`))

	svgOpen = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M9.5 2.5H13.5V6.5"/><path d="M13.5 2.5L7.5 8.5"/><path d="M12 9.5V12.5C12 13.1 11.6 13.5 11 13.5H3.5C2.9 13.5 2.5 13.1 2.5 12.5V5C2.5 4.4 2.9 4 3.5 4H6.5"/></svg>`))

	svgDrive = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="4" width="12" height="8" rx="2"/><circle cx="11" cy="8" r="0.8"/></svg>`))

	svgReset = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8A4.5 4.5 0 1 1 4.8 11.2"/><path d="M3.5 4.5V8H7"/></svg>`))

	svgFile = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M4 2.5H9.5L12.5 5.5V13.5H4V2.5Z"/><path d="M9.5 2.5V5.5H12.5"/></svg>`))

	svgClock = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="8" r="5.5"/><path d="M8 5V8L10 9.5"/></svg>`))

	svgSpark = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M8 2.5L9.4 6.6L13.5 8L9.4 9.4L8 13.5L6.6 9.4L2.5 8L6.6 6.6L8 2.5Z"/></svg>`))

	svgImage = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="2.5" y="3" width="11" height="10" rx="2"/><circle cx="6" cy="6.5" r="1"/><path d="M3.5 11.5L6.5 8.5L9 11L10.8 9.2L13 11.5"/></svg>`))

	svgCode = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M5.5 4.5L2.5 8L5.5 11.5"/><path d="M10.5 4.5L13.5 8L10.5 11.5"/><path d="M9 3.5L7 12.5"/></svg>`))

	svgArchive = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="2.5" y="3" width="11" height="3" rx="1"/><path d="M3.5 6V12C3.5 12.6 3.9 13 4.5 13H11.5C12.1 13 12.5 12.6 12.5 12V6"/><path d="M6.5 9H9.5"/></svg>`))

	svgSnowflake = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M8 2V14"/><path d="M2.8 5L13.2 11"/><path d="M13.2 5L2.8 11"/><path d="M6.3 3.4L8 5L9.7 3.4"/><path d="M6.3 12.6L8 11L9.7 12.6"/></svg>`))
)

// allEmbeddedSVGs returns every built-in icon for verification in tests.
func allEmbeddedSVGs() []*ui.SVG {
	return []*ui.SVG{
		svgBrand,
		svgSearch,
		svgClose,
		svgPreview,
		svgSettings,
		svgFolder,
		svgOpen,
		svgDrive,
		svgReset,
		svgFile,
		svgClock,
		svgSpark,
		svgImage,
		svgCode,
		svgArchive,
		svgSnowflake,
	}
}
