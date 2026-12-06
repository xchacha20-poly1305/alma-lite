#!/bin/bash
set -euo pipefail

# Teach alma-server/lib/server.mjs to fall back to system PATH / /usr/bin for
# unbundled `bun` and `rtk` binaries.
# (`uv` and `lark-cli` already search process.env.PATH upstream.)

BASE_PATH="${1:?app base path required}"
SERVER_MJS="$BASE_PATH/alma-server/lib/server.mjs"

if [[ ! -f "$SERVER_MJS" ]]; then
    echo "Error: server.mjs not found: $SERVER_MJS" >&2
    exit 1
fi

echo "Patching server.mjs for system PATH fallback (bun, rtk)..."

rtk_before='".cargo","bin"),"/usr/local/bin","/opt/homebrew/bin"]'
rtk_after='".cargo","bin"),"/usr/local/bin","/usr/bin","/opt/homebrew/bin",...(process.env.PATH||"").split(":").filter(Boolean)]'

collect_marker_counts() {
    RTK_BEFORE="$rtk_before" \
    RTK_AFTER="$rtk_after" \
    LC_ALL=C perl -0ne '
        BEGIN {
            $rtk_before = $ENV{RTK_BEFORE};
            $rtk_after = $ENV{RTK_AFTER};
            $id = qr/[A-Za-z_\$][A-Za-z0-9_\$]*/;
            $bun_prefix = qr/let ($id)=process\.platform==="win32"\?"bun\.exe":"bun",($id)=process\.env\.ALMA_TEST_BUN_PATH;if\(\2\)return ($id)\.existsSync\(\2\)\?\2:null;if\(process\.resourcesPath\)\{let ($id)=($id)\.join\(process\.resourcesPath,"bun",\1\);if\(\3\.existsSync\(\4\)\)return \4\}let ($id)=`\$\{process\.platform\}-\$\{process\.arch\}`,($id)=\[\5\.join\(($id)\.getAppPath\(\),"vendor","bun",\6,\1\),\5\.join\(\8\.getAppPath\(\),"\.\.","vendor","bun",\6,\1\)\];for\(let ($id) of \7\)if\(\3\.existsSync\(\9\)\)return \9;/;
            $bun_before = qr/${bun_prefix}return null\}/;
            $bun_after = qr/${bun_prefix}for\(let \9 of \(process\.env\.PATH\|\|""\)\.split\(":"\)\.concat\(\["\/usr\/local\/bin","\/usr\/bin"\]\)\)\{if\(\9&&\3\.existsSync\(\9\+"\/"\+\1\)\)return \9\+"\/"\+\1\}return null\}/;
        }
        $counts[0] += () = /\Q$rtk_before\E/g;
        $counts[1] += () = /\Q$rtk_after\E/g;
        $counts[2]++ while /$bun_before/g;
        $counts[3]++ while /$bun_after/g;
        END {
            print join " ", map { $counts[$_] || 0 } 0 .. 3;
        }' \
        "$SERVER_MJS"
}

read -r rtk_before_count rtk_after_count bun_before_count bun_after_count \
    <<< "$(collect_marker_counts)"

if [[ "$rtk_before_count" -eq 0 ]] && [[ "$rtk_after_count" -eq 1 ]] &&
    [[ "$bun_before_count" -eq 0 ]] && [[ "$bun_after_count" -eq 1 ]]; then
    echo "  ✓ System PATH fallback patch already applied, skipping"
    exit 0
fi

if [[ "$rtk_before_count" -ne 1 ]] || [[ "$rtk_after_count" -ne 0 ]]; then
    echo "Error: expected exactly 1 unpatched rtk marker and 0 patched markers, found unpatched=$rtk_before_count patched=$rtk_after_count" >&2
    exit 1
fi

if [[ "$bun_before_count" -ne 1 ]] || [[ "$bun_after_count" -ne 0 ]]; then
    echo "Error: expected exactly 1 unpatched bun marker and 0 patched markers, found unpatched=$bun_before_count patched=$bun_after_count" >&2
    exit 1
fi

RTK_BEFORE="$rtk_before" \
RTK_AFTER="$rtk_after" \
LC_ALL=C perl -0777 -i -pe '
    BEGIN {
        $rtk_before = $ENV{RTK_BEFORE};
        $rtk_after = $ENV{RTK_AFTER};
        $id = qr/[A-Za-z_\$][A-Za-z0-9_\$]*/;
        $bun_before = qr/(let ($id)=process\.platform==="win32"\?"bun\.exe":"bun",($id)=process\.env\.ALMA_TEST_BUN_PATH;if\(\3\)return ($id)\.existsSync\(\3\)\?\3:null;if\(process\.resourcesPath\)\{let ($id)=($id)\.join\(process\.resourcesPath,"bun",\2\);if\(\4\.existsSync\(\5\)\)return \5\}let ($id)=`\$\{process\.platform\}-\$\{process\.arch\}`,($id)=\[\6\.join\(($id)\.getAppPath\(\),"vendor","bun",\7,\2\),\6\.join\(\9\.getAppPath\(\),"\.\.","vendor","bun",\7,\2\)\];for\(let ($id) of \8\)if\(\4\.existsSync\(\10\)\)return \10;)return null\}/;
    }
    my $r1 = s/\Q$rtk_before\E/$rtk_after/g;
    die "Unexpected rtk replacement count: $r1\n" unless $r1 == 1;
    my $r2 = s/$bun_before/${1}for(let ${10} of (process.env.PATH||"").split(":").concat(["\/usr\/local\/bin","\/usr\/bin"])){if(${10}&&${4}.existsSync(${10}+"\/"+${2}))return ${10}+"\/"+${2}}return null}/g;
    die "Unexpected bun replacement count: $r2\n" unless $r2 == 1;
' "$SERVER_MJS"

read -r rtk_before_after rtk_after_after bun_before_after bun_after_after \
    <<< "$(collect_marker_counts)"

if [[ "$rtk_before_after" -ne 0 ]] || [[ "$rtk_after_after" -ne 1 ]] ||
    [[ "$bun_before_after" -ne 0 ]] || [[ "$bun_after_after" -ne 1 ]]; then
    echo "Error: post-patch verification failed (rtk=$rtk_before_after/$rtk_after_after, bun=$bun_before_after/$bun_after_after)" >&2
    exit 1
fi

echo "  ✓ Patched server.mjs for system bun and rtk PATH fallback"
