#!/bin/bash
set -euo pipefail

# Unit tests for repository-maintained patches under scripts/patches/.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APPLY_SCRIPT="$SCRIPT_DIR/apply-patches.sh"
UNBUNDLE_PATCH="$SCRIPT_DIR/patches/001-unbundle-cli-tools.sh"
FALLBACK_PATCH="$SCRIPT_DIR/patches/002-system-path-fallback.sh"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

make_sample_server_mjs() {
    local bin_var="${1:-e}"
    local env_var="${2:-n}"
    local fs_var="${3:-kGe}"
    local out_var="${4:-o}"
    local path_var="${5:-_Ge}"
    local plat_var="${6:-r}"
    local arr_var="${7:-i}"
    local app_var="${8:-Ge}"

    cat << EOF
function findBun(){if(Oj())return null;let ${bin_var}=process.platform==="win32"?"bun.exe":"bun",${env_var}=process.env.ALMA_TEST_BUN_PATH;if(${env_var})return ${fs_var}.existsSync(${env_var})?${env_var}:null;if(process.resourcesPath){let ${out_var}=${path_var}.join(process.resourcesPath,"bun",${bin_var});if(${fs_var}.existsSync(${out_var}))return ${out_var}}let ${plat_var}=\`\${process.platform}-\${process.arch}\`,${arr_var}=[${path_var}.join(${app_var}.getAppPath(),"vendor","bun",${plat_var},${bin_var}),${path_var}.join(${app_var}.getAppPath(),"..","vendor","bun",${plat_var},${bin_var})];for(let ${out_var} of ${arr_var})if(${fs_var}.existsSync(${out_var}))return ${out_var};return null}
function findRtk(){let t=process.platform==="win32",c=t?[yh.join(yte.homedir(),".cargo","bin")]:[yh.join(yte.homedir(),".local","bin"),yh.join(yte.homedir(),".cargo","bin"),"/usr/local/bin","/opt/homebrew/bin"];return c}
EOF
}

make_fixture_app() {
    local dir="$1"
    shift || true
    mkdir -p "$dir/alma-server/lib" \
        "$dir/alma-server/resources/bun" \
        "$dir/alma-server/resources/uv" \
        "$dir/alma-server/resources/lark-cli" \
        "$dir/alma-server/resources/rtk"
    printf 'bun' > "$dir/alma-server/resources/bun/bun"
    printf 'uv' > "$dir/alma-server/resources/uv/uv"
    printf 'lark' > "$dir/alma-server/resources/lark-cli/lark-cli"
    printf 'rtk' > "$dir/alma-server/resources/rtk/rtk"
    make_sample_server_mjs "$@" > "$dir/alma-server/lib/server.mjs"
}

assert_fails() {
    local desc="$1"
    shift
    if "$@" >/dev/null 2>&1; then
        echo "FAIL: expected failure for: $desc" >&2
        exit 1
    fi
    echo "  ✓ $desc"
}

echo "Running patch unit tests..."

# 1. Happy path + idempotence via apply-patches.sh
app1="$TMP_DIR/app1"
make_fixture_app "$app1"
"$APPLY_SCRIPT" "$app1" >/dev/null
if [[ ! -x "$app1/alma-server/resources/bun/bun" ]] || ! grep -Fq "# alma-lite bun shim" "$app1/alma-server/resources/bun/bun"; then
    echo "FAIL: expected bun/bun to be replaced with executable alma-lite shim" >&2
    exit 1
fi
for rel in uv/uv lark-cli/lark-cli rtk/rtk; do
    if [[ -e "$app1/alma-server/resources/$rel" ]]; then
        echo "FAIL: expected $rel to be removed" >&2
        exit 1
    fi
done
# Second run must skip cleanly
"$APPLY_SCRIPT" "$app1" >/dev/null
echo "  ✓ happy path and idempotence"

# 1b. Runtime behavior of the bun shim
fake_host_bin="$TMP_DIR/host-bin"
mkdir -p "$fake_host_bin" "$app1/alma-server/resources/cli" "$app1/alma-server/runtime"
cat > "$fake_host_bin/bun" << 'EOF'
#!/bin/sh
printf 'host-bun:%s\n' "$*"
EOF
chmod +x "$fake_host_bin/bun"
printf '#!/usr/bin/env node\n' > "$app1/alma-server/resources/cli/alma"
chmod +x "$app1/alma-server/resources/cli/alma"
cat > "$app1/alma-server/runtime/alma-server" << 'EOF'
#!/bin/sh
printf 'bundled-node:%s\n' "$*"
EOF
chmod +x "$app1/alma-server/runtime/alma-server"

# Delegates to host bun in PATH (and skips itself even if resources/bun is first in PATH)
shim_out=$(PATH="$app1/alma-server/resources/bun:$fake_host_bin" HOME="$TMP_DIR/empty-home" \
    "$app1/alma-server/resources/bun/bun" "$app1/alma-server/resources/cli/alma" status)
if [[ "$shim_out" != "host-bun:$app1/alma-server/resources/cli/alma status" ]]; then
    echo "FAIL: expected shim to delegate to host bun, got: $shim_out" >&2
    exit 1
fi

# Without host bun, falls back to bundled Node runtime for resources/cli/alma
# Use a custom shim copy that only searches PATH (since /usr/bin/bun may exist on this host)
shim_no_host="$TMP_DIR/bun-no-host"
sed 's|/usr/local/bin /usr/bin||' "$app1/alma-server/resources/bun/bun" > "$shim_no_host"
chmod +x "$shim_no_host"
mkdir -p "$TMP_DIR/app-fallback/alma-server/resources/bun" \
    "$TMP_DIR/app-fallback/alma-server/resources/cli" \
    "$TMP_DIR/app-fallback/alma-server/runtime"
cp "$shim_no_host" "$TMP_DIR/app-fallback/alma-server/resources/bun/bun"
cp "$app1/alma-server/resources/cli/alma" "$TMP_DIR/app-fallback/alma-server/resources/cli/alma"
cp "$app1/alma-server/runtime/alma-server" "$TMP_DIR/app-fallback/alma-server/runtime/alma-server"

fallback_out=$(PATH="$TMP_DIR/empty-bin" HOME="$TMP_DIR/empty-home" \
    "$TMP_DIR/app-fallback/alma-server/resources/bun/bun" "$TMP_DIR/app-fallback/alma-server/resources/cli/alma" health)
if [[ "$fallback_out" != "bundled-node:$TMP_DIR/app-fallback/alma-server/resources/cli/alma health" ]]; then
    echo "FAIL: expected cli/alma fallback to bundled node runtime, got: $fallback_out" >&2
    exit 1
fi

# Without host bun, non-CLI invocation fails cleanly with exit 127
set +e
PATH="$TMP_DIR/empty-bin" HOME="$TMP_DIR/empty-home" \
    "$TMP_DIR/app-fallback/alma-server/resources/bun/bun" --version >/dev/null 2>&1
rc=$?
set -e
if [[ "$rc" -ne 127 ]]; then
    echo "FAIL: expected exit 127 when bun missing for non-CLI invocation, got: $rc" >&2
    exit 1
fi
echo "  ✓ bun shim delegates to host bun, avoids self-recursion, and falls back for cli/alma"

# 2. Renamed minified identifiers for bun lookup
app2="$TMP_DIR/app2"
make_fixture_app "$app2" a b fsMod item pathMod triplet list appMod
"$APPLY_SCRIPT" "$app2" >/dev/null
"$APPLY_SCRIPT" "$app2" >/dev/null
echo "  ✓ renamed minified identifiers"

# 3. Runtime verification of patched JS using node (if node is available)
if NODE_BIN="$(command -v node 2>/dev/null)"; then
    fake_bin="$TMP_DIR/fake-bin"
    mkdir -p "$fake_bin"
    printf '#!/bin/sh\n' > "$fake_bin/bun"
    chmod +x "$fake_bin/bun"

    node_out=$(PATH="$fake_bin" "$NODE_BIN" --input-type=module -e "
        import fs from 'node:fs';
        import path from 'node:path';
        const src = fs.readFileSync('$app2/alma-server/lib/server.mjs', 'utf8');
        const wrapped = src + '\nexport { findBun, findRtk };';
        const tmp = '$TMP_DIR/check.mjs';
        const preamble = 'import fsMod from \"node:fs\"; import pathMod from \"node:path\"; const Oj = () => null; const appMod = { getAppPath: () => \"/nonexistent\" }; const yh = pathMod; const yte = { homedir: () => \"/nonexistent\" };\n';
        fs.writeFileSync(tmp, preamble + wrapped);
        const mod = await import(tmp);
        // Set process.resourcesPath to app2 resources (which has our bun/bun shim)
        // and verify findBun() skips the shim and returns the real host bun from PATH.
        process.resourcesPath = '$app2/alma-server/resources';
        const bunPath = mod.findBun();
        const rtkDirs = mod.findRtk();
        if (bunPath !== '$fake_bin/bun') throw new Error('Expected $fake_bin/bun, got ' + bunPath);
        if (!rtkDirs.includes('/usr/bin')) throw new Error('Expected /usr/bin in rtkDirs: ' + rtkDirs);
        if (!rtkDirs.includes('$fake_bin')) throw new Error('Expected PATH dir in rtkDirs: ' + rtkDirs);
        console.log('OK');
    ")
    if [[ "$node_out" != "OK" ]]; then
        echo "FAIL: runtime check failed: $node_out" >&2
        exit 1
    fi
    echo "  ✓ patched JS skips bun shim and resolves host bun and rtk from PATH and /usr/bin"
fi

# 4. Partial unbundle state must fail
app3="$TMP_DIR/app3"
make_fixture_app "$app3"
rm -f "$app3/alma-server/resources/uv/uv"
assert_fails "partial bundled CLI state rejected" "$UNBUNDLE_PATCH" "$app3"

# 5. Missing markers must fail
app4="$TMP_DIR/app4"
make_fixture_app "$app4"
printf 'console.log("changed upstream");\n' > "$app4/alma-server/lib/server.mjs"
assert_fails "missing server.mjs markers rejected" "$FALLBACK_PATCH" "$app4"

# 6. Duplicate markers must fail
app5="$TMP_DIR/app5"
make_fixture_app "$app5"
{ make_sample_server_mjs; make_sample_server_mjs; } > "$app5/alma-server/lib/server.mjs"
assert_fails "duplicate server.mjs markers rejected" "$FALLBACK_PATCH" "$app5"

# 7. Partial server.mjs patch (only rtk patched) must fail
app6="$TMP_DIR/app6"
make_fixture_app "$app6"
RTK_BEFORE='".cargo","bin"),"/usr/local/bin","/opt/homebrew/bin"]' \
RTK_AFTER='".cargo","bin"),"/usr/local/bin","/usr/bin","/opt/homebrew/bin",...(process.env.PATH||"").split(":").filter(Boolean)]' \
perl -0777 -i -pe 'BEGIN { $a = $ENV{RTK_BEFORE}; $b = $ENV{RTK_AFTER}; } s/\Q$a\E/$b/g' "$app6/alma-server/lib/server.mjs"
assert_fails "partial server.mjs patch rejected" "$FALLBACK_PATCH" "$app6"

echo "All patch unit tests passed!"
