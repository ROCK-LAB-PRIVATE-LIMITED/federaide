#!/usr/bin/env bash
# Exercise actual process startup and the low-memory worker protocol on the host.
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/coverage" "$tmp/home"
cp go.mod "$tmp/check.mod"
if [ -f go.sum ]; then cp go.sum "$tmp/check.sum"; fi
for target in federaide iphone; do
    go build -mod=mod -modfile="$tmp/check.mod" -cover -covermode=set \
        -o "$tmp/$target" "./cmd/$target"
done
(
    cd "$tmp"
    export HOME="$tmp/home" USERPROFILE="$tmp/home" GOCOVERDIR="$tmp/coverage"
    unset TERM COLORTERM
    for target in federaide iphone; do
        name=federaide
        "./$target" --help > help.txt
        grep -F "Usage: $name " help.txt
        if "./$target" --prompt hello --resume 2 > conflict.txt 2>&1; then
            echo "Conflicting prompt and resume flags were accepted" >&2
            exit 1
        else
            test "$?" -eq 1
            grep -F 'incompatible' conflict.txt
        fi
        mkdir "$target-work"
        printf '{"workspace_dir":"%s-work","output_path":"test.pdf","markdown":"# Test document","low_mem":true}' "$target" > job.json
        "./$target" --make-pdf job.json
        "./$target" --render-pdf "$target-work/test.pdf" "$target-pages" 72 1200000
        test "$(cat "$target-pages/count.txt")" = 1
        "./$target" --render-image "$target-pages/"*.png "$target-frames" 1 1 1 1
        test "$(cat "$target-frames/count.txt")" = 1
        test -s "$target-frames/"*.png

        cp "$target-pages/"*.png picture.png
        printf '%s' '{"path":"picture.docx","create":true,"ops":[{"op":"image","image":"picture.png"}]}' |
            "./$target" --office-worker > picture.docx
        printf '%s' '{"path":"picture.docx","ops":[{"op":"format_image","paragraph":1,"align":"center","caption":"Worker figure","numbered":true}]}' |
            "./$target" --office-worker > edited.docx
        printf '%s' '{"path":"edited.docx"}' | "./$target" --office-worker > preview.txt
        grep -F 'align=center image' preview.txt
        grep -F 'Figure 1. Worker figure' preview.txt

        # Both entry points must route Office jobs before launching the UI.
        for format in docx xlsx pptx; do
            case "$format" in
                docx) op='{"op":"paragraph","text":"OfficeProbe"}' ;;
                xlsx) op='{"op":"write","cell":"A1","rows":[["OfficeProbe"]]}' ;;
                pptx) op='{"op":"slide","title":"OfficeProbe"}' ;;
            esac
            printf '{"path":"probe.%s","create":true,"ops":[%s]}' "$format" "$op" |
                "./$target" --office-worker > "probe.$format"
            printf '{"path":"probe.%s"}' "$format" | "./$target" --office-worker > preview.txt
            grep -F OfficeProbe preview.txt
        done
    done
)
go run -mod=mod -modfile="$tmp/check.mod" tests/cli_terminal.go "$tmp"
if [ "$#" -gt 0 ]; then
    go tool covdata textfmt -i="$tmp/coverage" -o="$1"
fi
