#!/bin/bash
set -euo pipefail

# Teach alma-server/lib/server.mjs to resolve host `bun` and `rtk` from system
# PATH / standard install directories (and skip the bundled resources/bun/bun
# shim in findBun so bun availability checks accurately reflect host bun).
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
            $id = "[A-Za-z_\\\$][A-Za-z0-9_\\\$]*";
            $bun_head = "let ($id)=process\\.platform===\"win32\"\\?\"bun\\.exe\":\"bun\",($id)=process\\.env\\.ALMA_TEST_BUN_PATH;if\\(\\g{2}\\)return ($id)\\.existsSync\\(\\g{2}\\)\\?\\g{2}:null;";
            $bun_tail = "let ($id)=($id)\\.join\\(process\\.resourcesPath,\"bun\",\\g{1}\\);if\\(\\g{3}\\.existsSync\\(\\g{4}\\)\\)return \\g{4}\\}let ($id)=`\\\$\\{process\\.platform\\}-\\\$\\{process\\.arch\\}`,($id)=\\[\\g{5}\\.join\\(($id)\\.getAppPath\\(\\),\"vendor\",\"bun\",\\g{6},\\g{1}\\),\\g{5}\\.join\\(\\g{8}\\.getAppPath\\(\\),\"\\.\\.\",\"vendor\",\"bun\",\\g{6},\\g{1}\\)\\];for\\(let ($id) of \\g{7}\\)if\\(\\g{3}\\.existsSync\\(\\g{9}\\)\\)return \\g{9};";
            $bun_before = qr/${bun_head}if\(process\.resourcesPath\)\{${bun_tail}return null\}/;
            $bun_after = qr/${bun_head}if\(false&&process\.resourcesPath\)\{${bun_tail}for\(let \g{9} of \(process\.env\.PATH\|\|""\)\.split\(":"\)\.concat\(\[process\.env\.HOME\?process\.env\.HOME\+"\/\.bun\/bin":"",process\.env\.HOME\?process\.env\.HOME\+"\/\.local\/bin":"","\/usr\/local\/bin","\/usr\/bin"\]\)\)\{if\(\g{9}&&\g{3}\.existsSync\(\g{9}\+"\/"\+\g{1}\)\)return \g{9}\+"\/"\+\g{1}\}return null\}/;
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
        $bun_before = qr/(let ($id)=process\.platform==="win32"\?"bun\.exe":"bun",($id)=process\.env\.ALMA_TEST_BUN_PATH;if\(\g{3}\)return ($id)\.existsSync\(\g{3}\)\?\g{3}:null;)if\(process\.resourcesPath\)\{(let ($id)=($id)\.join\(process\.resourcesPath,"bun",\g{2}\);if\(\g{4}\.existsSync\(\g{6}\)\)return \g{6}\}let ($id)=`\$\{process\.platform\}-\$\{process\.arch\}`,($id)=\[\g{7}\.join\(($id)\.getAppPath\(\),"vendor","bun",\g{8},\g{2}\),\g{7}\.join\(\g{10}\.getAppPath\(\),"\.\.","vendor","bun",\g{8},\g{2}\)\];for\(let ($id) of \g{9}\)if\(\g{4}\.existsSync\(\g{11}\)\)return \g{11};)return null\}/;
    }
    my $r1 = s/\Q$rtk_before\E/$rtk_after/g;
    die "Unexpected rtk replacement count: $r1\n" unless $r1 == 1;
    my $r2 = s/$bun_before/${1}if(false&&process.resourcesPath){${5}for(let ${11} of (process.env.PATH||"").split(":").concat([process.env.HOME?process.env.HOME+"\/.bun\/bin":"",process.env.HOME?process.env.HOME+"\/.local\/bin":"","\/usr\/local\/bin","\/usr\/bin"])){if(${11}&&${4}.existsSync(${11}+"\/"+${2}))return ${11}+"\/"+${2}}return null}/g;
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
