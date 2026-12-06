#!/bin/sh
# Copyright (C) 2023-2026 QuantumNous
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU Affero General Public License as
# published by the Free Software Foundation, either version 3 of the
# License, or (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
# GNU Affero General Public License for more details.
#
# You should have received a copy of the GNU Affero General Public License
# along with this program. If not, see <https://www.gnu.org/licenses/>.
#
# For commercial licensing, please contact support@quantumnous.com

export LC_ALL=C
baseline=6e40d9a63
upstream=https://github.com/QuantumNous/new-api
footer=web/src/components/layout/components/footer.tsx
sync_script=web/scripts/sync-i18n.mjs
project_source=web/src/features/legal/project-source.ts
notice_attribution='Frontend design and development by New API contributors.'
failed=0

pass() { printf 'PASS %s\n' "$*"; }
fail() { printf 'FAIL %s\n' "$*" >&2; failed=1; }

if [ "$(git rev-parse --show-prefix)" != "" ] ||
   ! git cat-file -e "$baseline^{commit}"; then
    fail "Run from the repository root with baseline commit $baseline available"
    exit 1
fi

# Separate Git read errors from a successful search with zero matches.
matching_files() {
    git grep -Il "$@"
    case $? in
        0|1) return 0 ;;
        *) return 1 ;;
    esac
}

count_matches() {
    source=$1
    kind=$2
    shift 2
    case "$kind" in
        link) pattern=$upstream ;;
        header) pattern='^Copyright (C) .* QuantumNous[[:space:]]*$' ;;
    esac

    # Git narrows the file list. Read baseline blobs through git show and
    # inspect the working files directly, including uncommitted changes.
    if [ "$source" = baseline ]; then
        files=$(matching_files -e "$pattern" "$baseline" -- "$@") || return 1
    else
        files=$(matching_files --untracked -e "$pattern" -- "$@") || return 1
    fi

    total=0
    while IFS= read -r file; do
        [ -n "$file" ] || continue
        if [ "$source" = baseline ]; then
            contents=$(git show "$file") || return 1
        else
            contents=$(cat "$file") || return 1
        fi
        count=$(printf '%s\n' "$contents" | awk -v kind="$kind" -v link="$upstream" '
            kind == "link" {
                while ((pos = index($0, link)) > 0) {
                    count++
                    $0 = substr($0, pos + length(link))
                }
                next
            }
            { sub(/\r$/, "") }
            NR == 1 && /^#!/ { next }
            !started {
                if ($0 != "/*") exit
                started = 1
                next
            }
            /^Copyright \(C\) .+ QuantumNous$/ { owner = 1 }
            /^it under the terms of the GNU Affero General Public License as$/ { agpl = 1 }
            /^\*\/$/ { count = owner && agpl; exit }
            END { print count + 0 }
        ') || return 1
        total=$((total + count))
    done <<EOF_FILES
$files
EOF_FILES
    printf '%s\n' "$total"
}

check_count() {
    label=$1
    shift
    if ! minimum=$(count_matches baseline "$@") ||
       ! actual=$(count_matches worktree "$@"); then
        fail "$label could not be counted"
    elif [ "$actual" -lt "$minimum" ]; then
        fail "$label ($actual, baseline $minimum)"
    else
        pass "$label ($actual, baseline $minimum)"
    fi
}

for file in LICENSE NOTICE THIRD-PARTY-LICENSES.md; do
    if [ -f "$file" ]; then
        pass "$file exists"
    else
        fail "$file is missing"
    fi
done

if git show "$baseline:LICENSE" | cmp -s - LICENSE; then
    pass 'LICENSE matches baseline byte for byte'
else
    fail 'LICENSE differs from baseline or could not be read'
fi

if notice=$(git show "$baseline:NOTICE"); then
    if missing=$(printf '%s\n' "$notice" | awk '
        FILENAME == ARGV[1] { present[$0]++; next }
        --present[$0] < 0 {
            if ($0 == "") print "(blank line)"
            else print $0
        }
    ' NOTICE -); then
        if [ -z "$missing" ]; then
            pass 'NOTICE preserves every baseline line'
        else
            while IFS= read -r line; do
                fail "NOTICE missing baseline line: $line"
            done <<EOF_MISSING
$missing
EOF_MISSING
        fi
    else
        fail 'NOTICE could not be read'
    fi
else
    fail 'Baseline NOTICE could not be read'
fi

if grep -Fq "$baseline" MODIFICATIONS.md; then
    pass "MODIFICATIONS.md records baseline $baseline"
else
    fail "MODIFICATIONS.md is missing or does not record baseline $baseline"
fi

check_count 'Upstream link occurrences in web/src' link web/src

if grep -Fq 'function ProjectAttribution(' "$footer" &&
   grep -Fq '<ProjectAttribution ' "$footer" &&
   grep -Fq "href='$upstream'" "$footer"; then
    pass 'Footer attribution component and upstream link'
else
    fail 'Footer attribution component or upstream link is missing'
fi

if grep -Fq "'projectAttributionSuffix'" "$footer" &&
   grep -Fq 't(NEW_API_FOOTER_ATTRIBUTION_KEY)' "$footer" &&
   grep -Fq 'const OBFUSCATED_KEYS' "$sync_script" &&
   grep -Fq "'footer.new\\\\u0061pi.projectAttributionSuffix'" "$sync_script"; then
    pass 'Footer attribution i18n key and sync entry'
else
    fail 'Footer attribution i18n key or sync entry is missing'
fi

for locale in en zh zh-TW fr ja ru vi; do
    if grep -Fq '"footer.new\u0061pi.projectAttributionSuffix":' "web/src/i18n/locales/$locale.json"; then
        pass "Footer attribution i18n key in $locale"
    else
        fail "Footer attribution i18n key is missing in $locale"
    fi
done

check_count 'Go files with upstream AGPL headers' header '*.go'
check_count 'Frontend files with upstream AGPL headers' header \
    'web/src/*.cjs' 'web/src/*.css' 'web/src/*.js' 'web/src/*.jsx' \
    'web/src/*.mjs' 'web/src/*.scss' 'web/src/*.ts' 'web/src/*.tsx' \
    'web/scripts/*.cjs' 'web/scripts/*.css' 'web/scripts/*.js' 'web/scripts/*.jsx' \
    'web/scripts/*.mjs' 'web/scripts/*.scss' 'web/scripts/*.ts' 'web/scripts/*.tsx'

# Check the production source so a copy in a test cannot satisfy NOTICE.
if grep -Fq -- "'$notice_attribution'" "$project_source"; then
    pass 'Verbatim NOTICE attribution in UI source'
else
    fail "Verbatim NOTICE attribution is missing from $project_source"
fi

# Match the quoted JSON key followed by a colon, excluding string values.
locale_matches=$(grep -El "\"\${notice_attribution%.}[.]\"[[:space:]]*:" web/src/i18n/locales/*.json)
case $? in
    0) fail "NOTICE attribution is an i18n key in: $locale_matches" ;;
    1) pass 'NOTICE attribution is absent from i18n keys' ;;
    *) fail 'NOTICE attribution i18n keys could not be checked' ;;
esac

exit "$failed"
