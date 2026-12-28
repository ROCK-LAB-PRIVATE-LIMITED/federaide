Standard Symbols PS 2.00 is copyright 2015 by URW Software. The unmodified
Type 1 font is from the URW Base 35 collection and is distributed under the
GNU Affero General Public License version 3, found in the repository root.
The [upstream font license](https://github.com/ArtifexSoftware/urw-base35-fonts/blob/master/LICENSE)
also grants an exception for embedding its font programs in PostScript and
PDF documents that use them to display or print text.

Noto Sans Bengali 3.011 and Noto Sans Devanagari 2.007 are unmodified
TrueType fonts from the Noto project. They are redistributed under the
[SIL Open Font License](NotoSans-OFL.txt).

The PDF tools look for fallback fonts by Unicode glyph coverage. Place TTF,
OTF, TTC, or OTC files in the workspace's `fonts/` directory. On desktop
the tools also look in the system and user font directories. For a PDF that
already exists, the reader checks for a `fonts/` directory beside the PDF.
The iPhone worker supports the same file formats and keeps a smaller font
memory budget.

When local fonts lack a glyph, the PDF tool can fetch a Noto WOFF1 subset
from Fontsource and cache the decoded font under `~/.federaide/core/fonts/`.
It requests only font families and subset files. Embedded fonts and cached
subsets can be used offline. The Bengali, Devanagari, and Standard Symbols
fonts are still embedded in the executable.

### CSS fonts in renderpdf

Set `font-family` in `pdfstyle.css` at the workspace root, or pass a stylesheet
with `css_path`. For example, `body { font-family: "Noto Serif"; }` applies the
family to the document body. The renderer can use local or cached fonts. When
needed, it automatically downloads and caches supported remote fonts declared
with `@font-face` or found in an `@import` stylesheet. It also looks up custom
families on Google Fonts when it cannot resolve them from CSS sources or local
files. For an explicit remote font URL, use TrueType (`.ttf`) or WOFF1 (`.woff`).

### Language tags for fallback fonts

Pass an ordered `languages` array in the `renderpdf` tool arguments. For example,
`"languages": ["zh-Hant", "en"]` gives Traditional Chinese priority in a
Traditional Chinese and English document. Other useful tags are `zh-Hans` for
Simplified Chinese, `ja` for Japanese, and `ko` for Korean. Use a tag when
Chinese, Japanese, or Korean text contains shared Han characters and you want
the correct regional glyph forms. This is especially useful for Japanese
passages written entirely in kanji.

You can omit `languages` for most documents. The renderer detects scripts from
the text and defaults to Simplified Chinese for Han characters without a
regional hint. When available fonts lack glyphs, it automatically downloads and
caches the Noto font subsets needed for those characters.
