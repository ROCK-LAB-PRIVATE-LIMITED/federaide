#!/usr/bin/env sh
set -eu

# Bundle cmd/ and internal/ text files to the clipboard for AI Studio.
# Works on macOS (pbcopy) and Linux (wl-copy, xclip, xsel).

ROOT=$(cd "$(dirname "$0")" && pwd -P)
TMPDIR_WORK=$(mktemp -d "${TMPDIR:-/tmp}/copyexternal.XXXXXX")
trap 'rm -rf "$TMPDIR_WORK"' EXIT

BUNDLE_FILE="$TMPDIR_WORK/bundle.txt"
NOTES_FILE="$TMPDIR_WORK/csv_notes.txt"
TARGETS_FILE="$TMPDIR_WORK/targets.txt"
: > "$BUNDLE_FILE"
: > "$NOTES_FILE"
: > "$TARGETS_FILE"

to_stdout=0
for arg in "$@"; do
    if [ "$arg" = "--stdout" ]; then
        to_stdout=1
    else
        printf '%s\n' "$arg" >> "$TARGETS_FILE"
    fi
done

if [ ! -s "$TARGETS_FILE" ]; then
    printf 'cmd\ninternal\n' > "$TARGETS_FILE"
fi

is_text_file() {
    f="$1"
    base=$(basename "$f")
    lower=$(printf '%s' "$base" | tr '[:upper:]' '[:lower:]')
    case "$lower" in
        *.ttf|*.otf|*.woff|*.woff2|*.t1|*.pfb|*.zip|*.gz|*.tar|\
        *.png|*.jpg|*.jpeg|*.gif|*.webp|*.ico|*.pdf|\
        *.mp4|*.webm|*.mp3|*.wav|*.ogg|*.flac|\
        *.exe|*.so|*.dll|*.dylib|*.a|*.o|*.bin)
            return 1 ;;
    esac

    # Skip files with NUL bytes
    if ! LC_ALL=C tr -d '\000' < "$f" | cmp -s - "$f"; then
        return 1
    fi

    # Skip non-UTF-8 files
    if ! iconv -f UTF-8 -t UTF-8 "$f" >/dev/null 2>&1; then
        return 1
    fi

    return 0
}

is_ui_text_csv() {
    lower=$(printf '%s' "$(basename "$1")" | tr '[:upper:]' '[:lower:]')
    case "$lower" in
        ui_text*.csv) return 0 ;;
        *) return 1 ;;
    esac
}

strip_ui_csv() {
    src="$1"
    out="$2"
    meta="$3"

    LC_ALL=C awk -v meta="$meta" '
    function count_quotes(s,    n, i) {
        n = 0
        for (i = 1; i <= length(s); i++) {
            if (substr(s, i, 1) == "\"") n++
        }
        return n
    }
    function parse_csv_row(rec, fields,    n, i, len, c, in_q, val) {
        delete fields
        n = 1; val = ""; in_q = 0; len = length(rec)
        for (i = 1; i <= len; i++) {
            c = substr(rec, i, 1)
            if (in_q) {
                if (c == "\"") {
                    if (i < len && substr(rec, i + 1, 1) == "\"") {
                        val = val "\""; i++
                    } else {
                        in_q = 0
                    }
                } else {
                    val = val c
                }
            } else {
                if (c == "\"") {
                    in_q = 1
                } else if (c == ",") {
                    fields[n++] = val; val = ""
                } else {
                    val = val c
                }
            }
        }
        fields[n] = val
        return n
    }
    function csv_quote(s) {
        if (s ~ /[,"\n\r]/) {
            gsub(/"/, "\"\"", s)
            return "\"" s "\""
        }
        return s
    }
    function trim_lower(s) {
        gsub(/^[ \t\r\n]+|[ \t\r\n]+$/, "", s)
        return tolower(s)
    }
    BEGIN {
        bom = ""; buf = ""; qcount = 0; row_idx = 0
        id_col = 0; en_col = 0; valid = 0; dropped = ""
    }
    {
        line = $0
        sub(/\r$/, "", line)
        if (NR == 1 && substr(line, 1, 3) == "\357\273\277") {
            bom = "\357\273\277"
            line = substr(line, 4)
        }
        buf = (buf == "" && qcount == 0) ? line : (buf "\n" line)
        qcount += count_quotes(line)
        if (qcount % 2 != 0) next

        nf = parse_csv_row(buf, f)
        buf = ""; qcount = 0
        row_idx++

        if (row_idx == 1) {
            for (i = 1; i <= nf; i++) {
                col = trim_lower(f[i])
                if (col == "id" && id_col == 0) id_col = i
                else if (col == "en" && en_col == 0) en_col = i
            }
            if (id_col == 0 || en_col == 0) {
                valid = 0
                exit 0
            }
            for (i = 1; i <= nf; i++) {
                if (i != id_col && i != en_col) {
                    dropped = (dropped == "" ? f[i] : dropped "," f[i])
                }
            }
            if (dropped == "") {
                valid = 0
                exit 0
            }
            valid = 1
            printf "%s%s,%s", bom, csv_quote(f[id_col]), csv_quote(f[en_col])
        } else if (valid) {
            v1 = (id_col <= nf) ? f[id_col] : ""
            v2 = (en_col <= nf) ? f[en_col] : ""
            printf "\n%s,%s", csv_quote(v1), csv_quote(v2)
        }
    }
    END {
        if (valid) {
            printf "%d\t%s\n", row_idx - 1, dropped > meta
            close(meta)
        } else {
            printf "0\t\n" > meta
            close(meta)
        }
    }' "$src" > "$out"

    # Preserve original trailing newline if trimmed
    if [ -s "$meta" ]; then
        IFS='	' read -r _rows _dropped < "$meta"
        if [ -n "$_dropped" ]; then
            nl_check=$(tail -c 1 "$src" | wc -l)
            if [ "$nl_check" -eq 1 ]; then
                printf '\n' >> "$out"
            fi
            return 0
        fi
    fi
    return 1
}

# Collect files relative to ROOT
FILES_LIST="$TMPDIR_WORK/files.txt"
: > "$FILES_LIST"

cd "$ROOT"
while IFS= read -r target; do
    [ -n "$target" ] || continue
    if [ ! -e "$target" ]; then
        printf 'error: path not found: %s\n' "$target" >&2
        exit 1
    fi
    if [ -f "$target" ]; then
        clean=${target#./}
        printf '%s\n' "$clean" >> "$FILES_LIST"
    else
        find "$target" \
            \( -type d \( -name .git -o -name third_party -o -name node_modules -o -name __pycache__ -o -name build \) -prune \) \
            -o -type f -print | sed 's|^\./||' | LC_ALL=C sort >> "$FILES_LIST"
    fi
done < "$TARGETS_FILE"

file_count=0
bin_count=0

while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    if ! is_text_file "$rel"; then
        bin_count=$((bin_count + 1))
        continue
    fi

    content_src="$rel"
    if is_ui_text_csv "$rel"; then
        trimmed="$TMPDIR_WORK/trimmed.csv"
        meta="$TMPDIR_WORK/csv_meta.txt"
        if strip_ui_csv "$rel" "$trimmed" "$meta"; then
            IFS='	' read -r rows dropped < "$meta"
            orig_bytes=$(wc -c < "$rel" | tr -d ' ')
            new_bytes=$(wc -c < "$trimmed" | tr -d ' ')
            saved=$((orig_bytes - new_bytes))
            printf '  %s: dropped %s (%s rows, -%s B)\n' "$rel" "$dropped" "$rows" "$saved" >> "$NOTES_FILE"
            content_src="$trimmed"
        fi
    fi

    if [ "$file_count" -gt 0 ]; then
        printf '\n\n' >> "$BUNDLE_FILE"
    fi
    printf -- '--- %s ---\n' "$rel" >> "$BUNDLE_FILE"
    cat "$content_src" >> "$BUNDLE_FILE"
    file_count=$((file_count + 1))
done < "$FILES_LIST"

if [ "$to_stdout" -eq 1 ]; then
    cat "$BUNDLE_FILE"
else
    if command -v pbcopy >/dev/null 2>&1; then
        pbcopy < "$BUNDLE_FILE"
    elif command -v wl-copy >/dev/null 2>&1; then
        wl-copy < "$BUNDLE_FILE"
    elif command -v xclip >/dev/null 2>&1; then
        xclip -selection clipboard -i < "$BUNDLE_FILE"
    elif command -v xsel >/dev/null 2>&1; then
        xsel --clipboard --input < "$BUNDLE_FILE"
    else
        printf 'error: no clipboard tool found (install pbcopy, wl-clipboard, xclip, or xsel)\n' >&2
        exit 1
    fi
fi

total_bytes=$(wc -c < "$BUNDLE_FILE" | tr -d ' ')
printf 'copied %d files (%s bytes), skipped %d binary files\n' \
    "$file_count" "$total_bytes" "$bin_count" >&2
if [ -s "$NOTES_FILE" ]; then
    cat "$NOTES_FILE" >&2
fi