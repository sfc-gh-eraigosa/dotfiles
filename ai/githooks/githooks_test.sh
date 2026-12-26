#!/bin/bash
# Test driver for ai/githooks/{pre-commit,commit-msg,pre-push}.
#
# These hooks are the content-at-boundary layer: they scan what git is about to
# RECORD or PUBLISH, regardless of how the text got into the tree. The agent
# hook (privacy_guard.sh) sees only the tool call that wrote a file; a heredoc,
# `sed -i`, or `gss push` never passes through it. Git does see all of those.
#
# Hermetic: a throwaway repo + a throwaway bare "origin", a throwaway HOME
# carrying a controlled git identity, and core.hooksPath pointed straight at
# the repo's ai/githooks so the hooks under test are the ones in the tree.
#
# exit 0 = all pass, 1 = a failure.
set -u

HERE="$(cd "$(dirname "$0")" && pwd)"
PASS=0
FAIL=0

# Controlled identity for every git subprocess (NOT the test's own shell).
ID_USER="alice"
ID_HOST="alicebox"
ID_EMAIL="alice@example.com"

WORK="$(mktemp -d)"
HOME_T="$WORK/home"
REPO="$WORK/repo"
ORIGIN="$WORK/origin.git"
cleanup() { rm -rf "$WORK"; }
trap cleanup EXIT

mkdir -p "$HOME_T"
printf '[user]\n\tname = Alice\n\temail = %s\n[init]\n\tdefaultBranch = main\n' "$ID_EMAIL" > "$HOME_T/.gitconfig"

# g: run git with the controlled identity and the hooks under test.
g() {
    # shellcheck disable=SC2086 # the ${X:+X=$X} forms expand to zero or one word each
    env -i PATH="$PATH" HOME="$HOME_T" USER="$ID_USER" HOSTNAME="$ID_HOST" \
        GIT_CONFIG_GLOBAL="$HOME_T/.gitconfig" \
        ${PRIVACY_GUARD_TIMING_LOG:+PRIVACY_GUARD_TIMING_LOG=$PRIVACY_GUARD_TIMING_LOG} \
        ${PRIVACY_GUARD_BUDGET_MS:+PRIVACY_GUARD_BUDGET_MS=$PRIVACY_GUARD_BUDGET_MS} \
        ${STUB_GL_LOG:+STUB_GL_LOG=$STUB_GL_LOG} \
        ${T_EDITOR:+GIT_EDITOR=$T_EDITOR} \
        git -c core.hooksPath="$HERE" "$@"
}

git init -q --bare "$ORIGIN"
mkdir -p "$REPO"
g -C "$REPO" init -q
g -C "$REPO" remote add origin "$ORIGIN"
printf 'seed\n' > "$REPO/README.md"
g -C "$REPO" add README.md
g -C "$REPO" commit -q -m "seed" --no-verify
g -C "$REPO" push -q origin HEAD --no-verify

# usage: expect <ok|blocked> <label> -- <git args...>
expect() {
    local want="$1" label="$2"; shift 2; [ "$1" = "--" ] && shift
    local out rc good=1
    out=$(g "$@" 2>&1)
    rc=$?
    if [ "$want" = ok ] && [ "$rc" -eq 0 ]; then good=0; fi
    if [ "$want" = blocked ] && [ "$rc" -ne 0 ] && printf '%s' "$out" | grep -q "BLOCKED by privacy_guard"; then good=0; fi
    if [ "$good" -eq 0 ]; then
        echo "PASS: $label"; PASS=$((PASS+1))
    else
        echo "FAIL: $label (want $want, exit $rc) :: $out"; FAIL=$((FAIL+1))
    fi
}

stage() { # $1 = file, $2 = content
    printf '%s\n' "$2" > "$REPO/$1"
    g -C "$REPO" add "$1"
}

# ============================ pre-commit ========================================
# Content reaches the index by ANY route; the hook must judge the index itself.
stage leak.md "config lives at /home/$ID_USER/.ssh"
expect blocked "pre-commit: staged real home path is refused" -- -C "$REPO" commit -q -m "docs: paths"
g -C "$REPO" reset -q leak.md; rm -f "$REPO/leak.md"

stage leak.md "built on $ID_HOST last night"
expect blocked "pre-commit: staged hostname is refused" -- -C "$REPO" commit -q -m "docs: host"
g -C "$REPO" reset -q leak.md; rm -f "$REPO/leak.md"

stage leak.md "contact $ID_EMAIL for access"
expect blocked "pre-commit: staged git-config email is refused (identity from git config)" -- -C "$REPO" commit -q -m "docs: contact"
g -C "$REPO" reset -q leak.md; rm -f "$REPO/leak.md"

stage leak.md "host ${ID_USER}gigabyte answered on :22"
expect blocked "pre-commit: username as a PREFIX of a longer token is refused" -- -C "$REPO" commit -q -m "docs: fleet"
g -C "$REPO" reset -q leak.md; rm -f "$REPO/leak.md"

stage clean.md 'path is $HOME/.ssh, user is ${USER}, host is <host>'
expect ok "pre-commit: placeholders are allowed" -- -C "$REPO" commit -q -m "docs: placeholders"

# A leak that was ALREADY committed and is untouched by this commit is not this
# commit's fault; only ADDED lines are judged, or every later commit is blocked.
printf 'old %s line\n' "/home/$ID_USER" > "$REPO/history.md"
g -C "$REPO" add history.md
g -C "$REPO" commit -q -m "pre-existing" --no-verify
printf 'old %s line\nnew clean line\n' "/home/$ID_USER" > "$REPO/history.md"
g -C "$REPO" add history.md
expect ok "pre-commit: only ADDED lines are judged, pre-existing leaks do not block" -- -C "$REPO" commit -q -m "docs: append"

# One byte that is not text must not blind the guard: without -a, grep stops
# printing at the first NUL (or invalid UTF-8) and the rest is never judged.
# The byte sits past the first 8000, where git still calls the file text.
nul_file() { # $1 = file, $2 = the bad byte (printf escape), $3 = last line
    { awk 'BEGIN{for(i=0;i<3000;i++) print "ok ok"}'; printf "a $2 b\\n"; printf '%s\n' "$3"; } > "$REPO/$1"
    g -C "$REPO" add "$1"
}
for bad in '\000' '\377'; do
    nul_file nul.md "$bad" "config lives at /home/$ID_USER/.ssh"
    expect blocked "pre-commit: a leak AFTER a $bad byte is refused" -- -C "$REPO" commit -q -m "docs: nul"
    g -C "$REPO" reset -q nul.md; rm -f "$REPO/nul.md"
done
nul_file nul.md '\000' "nothing private"
expect ok "pre-commit: a clean file holding a NUL byte passes" -- -C "$REPO" commit -q -m "docs: clean nul"

# ============================ commit-msg ========================================
expect blocked "commit-msg: home path in the message is refused" -- -C "$REPO" commit -q --allow-empty -m "docs: see /home/$ID_USER/notes"
expect blocked "commit-msg: message from a FILE is judged too" -- -C "$REPO" commit -q --allow-empty -F "$(printf 'fix on %s\n' "$ID_HOST" > "$WORK/msg" && echo "$WORK/msg")"
expect ok "commit-msg: clean message passes" -- -C "$REPO" commit -q --allow-empty -m "docs: tidy"

# Trailers are where git identity is SUPPOSED to appear, and the author field
# already publishes the configured address on every commit. A *-by: trailer
# carrying the configured user.email is therefore not a leak; one carrying
# somebody ELSE's address still is.
expect ok "commit-msg: --signoff trailer with the configured git email is allowed" -- -C "$REPO" commit -q --allow-empty --signoff -m "docs: signed"
expect ok "commit-msg: Co-authored-by trailer with the configured git email is allowed" -- -C "$REPO" commit -q --allow-empty -m "docs: paired" -m "Co-authored-by: Alice <$ID_EMAIL>"
expect blocked "commit-msg: a trailer naming SOMEONE ELSE's address is still refused" -- -C "$REPO" commit -q --allow-empty -m "docs: paired" -m "Co-authored-by: Bob <bob@corp.example>"
expect blocked "commit-msg: the configured email OUTSIDE a trailer is still refused" -- -C "$REPO" commit -q --allow-empty -m "docs: mail $ID_EMAIL if this breaks"

# ============================ pre-push ==========================================
# Everything committed with --no-verify above must still be caught at the
# boundary that actually publishes it. This is the layer gss push / checkpoint
# hit, because they exec git push.
#
# First put the history so far (which carries the old history.md leak) on
# origin, bypassing the hook: the point of the next cases is what happens to
# NEW commits on top of a remote that already has a leak in its past.
g -C "$REPO" push -q origin HEAD --no-verify

stage pushed.md "deployed from /home/$ID_USER"
g -C "$REPO" commit -q -m "sneaky" --no-verify
expect blocked "pre-push: a leaked commit (made with --no-verify) is refused at push" -- -C "$REPO" push -q origin HEAD
g -C "$REPO" reset -q --hard HEAD~1

stage after.md "all clean here"
g -C "$REPO" commit -q --signoff -m "docs: clean follow-up"
expect ok "pre-push: clean commits (incl. a --signoff trailer) pass even when older history (already on origin) has a leak" -- -C "$REPO" push -q origin HEAD

nul_file nulpush.md '\000' "deployed from /home/$ID_USER"
g -C "$REPO" commit -q -m "sneaky nul" --no-verify
expect blocked "pre-push: a leak AFTER a NUL byte is refused" -- -C "$REPO" push -q origin HEAD
g -C "$REPO" reset -q --hard HEAD~1

g -C "$REPO" checkout -q -b feature
stage newbranch.md "host is $ID_HOST"
g -C "$REPO" commit -q -m "branch" --no-verify
expect blocked "pre-push: a NEW branch (no remote counterpart) is judged against what origin lacks" -- -C "$REPO" push -q -u origin feature
g -C "$REPO" reset -q --hard HEAD~1

# ============================ gitleaks + time budget =============================
# With gitleaks on PATH the git hooks get its ruleset too (stub: flags LEAKME).
STUBS="$WORK/stubs"; mkdir -p "$STUBS"
cat > "$STUBS/gitleaks" <<'SHIM'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "${STUB_GL_LOG:-/dev/null}"
report=""; prev=""
for a in "$@"; do [ "$prev" = "--report-path" ] && report="$a"; prev="$a"; done
if grep -q LEAKME; then
  [ -n "$report" ] && printf '[{"RuleID":"stub-rule","Description":"Stub Secret"}]\n' > "$report"; exit 2
fi
[ -n "$report" ] && printf '[]\n' > "$report"; exit 0
SHIM
chmod +x "$STUBS/gitleaks"
g -C "$REPO" checkout -q main
stage gl.md "api token LEAKME"
PATH="$STUBS:$PATH" expect blocked "pre-commit: a gitleaks finding is refused (stub rule)" -- -C "$REPO" commit -q -m "docs: gl"
g -C "$REPO" reset -q gl.md; rm -f "$REPO/gl.md"
stage gl.md "no secrets"
TLOG="$WORK/timing.log"
PATH="$STUBS:$PATH" PRIVACY_GUARD_TIMING_LOG="$TLOG" expect ok "pre-commit: clean content with gitleaks present passes" -- -C "$REPO" commit -q -m "docs: gl clean"
if [ -s "$TLOG" ] && grep -q $'\tpre-commit\t' "$TLOG" && grep -q $'\tcommit-msg\t' "$TLOG"; then echo "PASS: git hooks log their timing (pre-commit + commit-msg)"; PASS=$((PASS+1))
else echo "FAIL: timing log missing hook entries :: $(cat "$TLOG" 2>/dev/null)"; FAIL=$((FAIL+1)); fi
stage gl2.md "still clean"
out=$(PATH="$STUBS:$PATH" PRIVACY_GUARD_TIMING_LOG="$TLOG" PRIVACY_GUARD_BUDGET_MS=0 g -C "$REPO" commit -q -m "docs: slow" 2>&1); rc=$?
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -q SLOW; then echo "PASS: over budget => SLOW warning on stderr, commit still succeeds"; PASS=$((PASS+1))
else echo "FAIL: budget 0 should warn SLOW and not block (rc $rc) :: $out"; FAIL=$((FAIL+1)); fi

# ============================ escape hatch ======================================
stage skip.md "/home/$ID_USER on purpose"
out=$(env -i PATH="$PATH" HOME="$HOME_T" USER="$ID_USER" HOSTNAME="$ID_HOST" \
      GIT_CONFIG_GLOBAL="$HOME_T/.gitconfig" PRIVACY_GUARD_SKIP=1 \
      git -c core.hooksPath="$HERE" -C "$REPO" commit -q -m "reviewed exception" 2>&1); rc=$?
if [ "$rc" -eq 0 ]; then echo "PASS: PRIVACY_GUARD_SKIP=1 is an explicit, loud bypass"; PASS=$((PASS+1))
else echo "FAIL: PRIVACY_GUARD_SKIP=1 bypass (exit $rc) :: $out"; FAIL=$((FAIL+1)); fi

echo "----"

# --- what a diff does not show as plain added lines ---------------------------
LEAK="config lives at /home/$ID_USER/.ssh"
# gap <ok|blocked> <label> <file>: stage the file, try to commit it, clean up.
gap() {
    g -C "$REPO" add -A
    expect "$1" "pre-commit: $2" -- -C "$REPO" commit -q -m "docs: gap"
    g -C "$REPO" reset -q; g -C "$REPO" checkout -q -- . ; rm -f "$REPO/$3"
}
printf 'x\000y\n%s\n' "$LEAK" > "$REPO/early.md";                 gap blocked "a NUL near the start does not hide the text" early.md
printf 'x\000y\nnothing private\n' > "$REPO/early.md";            gap ok "a clean file git calls binary passes" early.md
printf 'x\000y\n%s\n' "$LEAK" > "$REPO/a b é.md";                 gap blocked "nor does a name with a space and an accent" "a b é.md"
printf '%s\n' "$LEAK" | iconv -f UTF-8 -t UTF-16 > "$REPO/u16.txt"; gap blocked "a UTF-16 file is read" u16.txt
printf '++ %s\n' "$LEAK" > "$REPO/trace.md";                      gap blocked "an added line that begins with ++ is judged" trace.md
head -c 60000 /dev/urandom > "$REPO/pic.bin";                      gap ok "random binary data passes" pic.bin
{ head -c 30000 /dev/urandom; printf '\n%s\n' "$LEAK"; head -c 30000 /dev/urandom; } > "$REPO/pic.bin"; gap blocked "a home path inside binary data is found" pic.bin

printf '%s\n' "$LEAK" > "$REPO/ext.md"; g -C "$REPO" add ext.md
g -C "$REPO" config diff.external true
expect blocked "pre-commit: an external diff tool does not blind the hook" -- -C "$REPO" commit -q -m "docs: ext"
g -C "$REPO" config --unset diff.external; g -C "$REPO" reset -q; rm -f "$REPO/ext.md"

ln -s README.md "$REPO/link.md"; g -C "$REPO" add link.md; g -C "$REPO" commit -q -m "a link" --no-verify
rm "$REPO/link.md"; printf '%s\n' "$LEAK" > "$REPO/link.md"; g -C "$REPO" add link.md
expect blocked "pre-commit: a symlink turned into a file is judged" -- -C "$REPO" commit -q -m "docs: type"
g -C "$REPO" reset -q --hard

expect blocked "commit-msg: a # line given with -m is judged" -- -C "$REPO" commit -q --allow-empty -m "docs: x" -m "# seen at /home/$ID_USER/x"

ED="$WORK/editor"; printf '#!/bin/sh\nprintf "docs: note\\n# seen at /home/%s/x\\n# Auf Branch %s\\n" > "$1"\n' "$ID_USER" "$ID_USER" > "$ED"; chmod +x "$ED"
expect ok "commit-msg: comment lines of an editor's text are git's to drop" -- -C "$REPO" -c core.editor="$ED" commit -q --allow-empty
expect blocked "commit-msg: unless commit.cleanup keeps them" -- -C "$REPO" -c core.editor="$ED" -c commit.cleanup=whitespace commit -q --allow-empty
expect blocked "commit-msg: the template's hint inside -m excuses nothing" -- -C "$REPO" commit -q --allow-empty -m "docs: x" -m "# Please enter the commit message" -m "# seen at /home/$ID_USER/x"

printf 'x\000y\n%s\n' "$LEAK" > "$REPO/q\"t	b.md"; g -C "$REPO" add -A
expect blocked "pre-commit: a quote and a tab in the name hide nothing" -- -C "$REPO" commit -q -m "docs: gap"
if env -i PATH="$PATH" HOME="$HOME_T" USER="$ID_USER" HOSTNAME="$ID_HOST" GIT_CONFIG_GLOBAL="$HOME_T/.gitconfig" PRIVACY_GUARD_GITLEAKS=0 TMPDIR="$WORK/absent" git -C "$REPO" -c core.hooksPath="$HERE" commit -q -m "docs: gap" >/dev/null 2>&1; then echo "FAIL: pre-commit: passes when a file can't be read"; FAIL=$((FAIL+1)); else echo "PASS: pre-commit: refuses when a file can't be read"; PASS=$((PASS+1)); fi
g -C "$REPO" reset -q --hard

printf '*.lock -diff\n' > "$REPO/.gitattributes"; printf '%s\n' "$LEAK" > "$REPO/a.lock"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "old" --no-verify
printf 'one more\n' >> "$REPO/a.lock"; g -C "$REPO" add -A
expect ok "pre-commit: old text in a file marked -diff is not this change's doing" -- -C "$REPO" commit -q -m "docs: lock"
printf 'and %s\n' "$LEAK" >> "$REPO/a.lock"; g -C "$REPO" add -A
expect blocked "pre-commit: a new line in it is" -- -C "$REPO" commit -q -m "docs: lock"
g -C "$REPO" reset -q --hard

KEYISH="AKIA""ABCDEFGHIJKLMNOP"
{ head -c 30000 /dev/urandom; printf '\n%s\n' "$KEYISH"; head -c 30000 /dev/urandom; } > "$REPO/store.bin"; gap blocked "a key inside binary data is found" store.bin
head -c 8000000 /dev/urandom > "$REPO/big.bin"; g -C "$REPO" add -A
if env -i PATH="$PATH" HOME="/home/bob" USER=bob HOSTNAME=bobs-box GIT_CONFIG_GLOBAL="$HOME_T/.gitconfig" PRIVACY_GUARD_GITLEAKS=0 PRIVACY_GUARD_TIMING_LOG="$WORK/t.log" XDG_STATE_HOME="$WORK/state" git -C "$REPO" -c core.hooksPath="$HERE" commit -q -m "docs: big" >/dev/null 2>&1; then echo "PASS: pre-commit: a three-letter login does not match random bytes"; PASS=$((PASS+1)); else echo "FAIL: pre-commit: a three-letter login matches random bytes"; FAIL=$((FAIL+1)); fi
g -C "$REPO" reset -q --hard

CUT='# ------------------------ >8 ------------------------'
printf '#!/bin/sh\nprintf "docs: note\\n%s\\nseen at /home/%s/x\\n" > "$1"\n' "$CUT" "$ID_USER" > "$ED"
expect blocked "commit-msg: a pasted scissors line hides nothing" -- -C "$REPO" -c core.editor="$ED" commit -q --allow-empty
printf '#!/bin/sh\nprintf "docs: note\\n# seen at /home/%s/x\\n" > "$1"\n' "$ID_USER" > "$ED"
expect blocked "commit-msg: with -m, cleanup=scissors cuts nothing" -- -C "$REPO" -c commit.cleanup=scissors commit -q --allow-empty -m "docs: x
$CUT
at /home/$ID_USER/x"
expect blocked "commit-msg: a look-alike of git's footer hides nothing" -- -C "$REPO" -c commit.cleanup=scissors commit -q --allow-empty -m "docs: x
$CUT
# a note
# at /home/$ID_USER/x"
expect blocked "commit-msg: cleanup=scissors keeps # lines" -- -C "$REPO" -c core.editor="$ED" -c commit.cleanup=scissors commit -q --allow-empty
expect blocked "commit-msg: another comment character makes # text" -- -C "$REPO" -c core.editor="$ED" -c core.commentChar=';' commit -q --allow-empty
# The leak is an old line in the diff that commit -v shows below its scissors.
printf '%s\n' "$LEAK" > "$REPO/v.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "old" --no-verify; printf 'new\n' > "$REPO/v.md"; g -C "$REPO" add -A
printf '#!/bin/sh\n{ echo "docs: v"; cat "$1"; } > "$1.n"; cat "$1.n" > "$1"\n' > "$ED"
expect ok "commit-msg: the diff commit -v shows is not the message" -- -C "$REPO" -c core.editor="$ED" commit -q -v
BR="$(g -C "$REPO" symbolic-ref --short HEAD)"; g -C "$REPO" checkout -q -b "$ID_USER/fix"
T_EDITOR=: expect ok "commit-msg: amend with GIT_EDITOR=: is not blamed for git's template" -- -c core.editor=: -C "$REPO" commit -q --amend --allow-empty
g -C "$REPO" checkout -q "$BR"

printf '*.lock -diff\n*foo -diff\n' > "$REPO/.gitattributes"; printf '%s\n' "$LEAK" > "$REPO/p.lock"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "old" --no-verify
g -C "$REPO" mv p.lock q.lock
expect ok "pre-commit: renaming a file git calls binary adds nothing" -- -C "$REPO" commit -q -m "docs: mv"
g -C "$REPO" mv .gitattributes attrs; printf '%s\n' "$LEAK" > "$REPO/r1.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "old" --no-verify; g -C "$REPO" mv r1.md r2.md
expect ok "pre-commit: a rename adds nothing with diff.renames off" -- -C "$REPO" -c diff.renames=false commit -q -m "docs: mv"
g -C "$REPO" mv attrs .gitattributes; g -C "$REPO" commit -q -m "attrs" --no-verify
printf 'clean\n' > "$REPO/1:foo"; g -C "$REPO" add -A
expect ok "pre-commit: a file named 1:foo can be read" -- -C "$REPO" commit -q -m "docs: colon"
printf 'plain\n' > "$REPO/nul.md"; printf 'a\n' > "$REPO/c.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "c" --no-verify; g -C "$REPO" checkout -q -b incoming
printf '%s\n' "$LEAK" | tee "$REPO/in.lock" > "$REPO/in.md"; printf 'x\000y\n' > "$REPO/nul.md"; printf 'b\n' > "$REPO/c.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "in" --no-verify
g -C "$REPO" checkout -q "$BR"; printf 'd\n' > "$REPO/c.md"; g -C "$REPO" commit -qam "d" --no-verify; g -C "$REPO" merge -q incoming > /dev/null 2>&1; printf 'e\n' > "$REPO/c.md"; g -C "$REPO" add -A
printf 'plain\nat %s/new\n' "$HOME_T" > "$REPO/nul.md"; g -C "$REPO" add -A
expect blocked "pre-commit: also where the other branch's version is binary" -- -C "$REPO" commit -q -m "docs: merge"
printf 'plain\n' > "$REPO/nul.md"
printf 'at %s/new\n' "$HOME_T" >> "$REPO/in.md"; g -C "$REPO" add -A
expect blocked "pre-commit: a line the merge itself adds is judged" -- -C "$REPO" commit -q -m "docs: merge"
printf '%s\n' "$LEAK" > "$REPO/in.md"; g -C "$REPO" add -A
expect ok "pre-commit: finishing a merge is not blamed for the other branch's file" -- -C "$REPO" commit -q -m "docs: merge"

# Pre-push cases commit past the hooks, then push. drop: back to the remote's tip.
drop() { g -C "$REPO" reset -q --hard "@{upstream}"; }
g -C "$REPO" checkout -q -B gaps; printf 'one\n' > "$REPO/m.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "base" --no-verify
g -C "$REPO" push -q -u origin gaps --no-verify
printf 'x\000y\n%s\n' "$LEAK" > "$REPO/early.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "one" --no-verify
g -C "$REPO" rm -q early.md; g -C "$REPO" commit -q -m "two" --no-verify
expect blocked "pre-push: a binary-looking file added and removed again is judged" -- -C "$REPO" push -q origin gaps
drop
g -C "$REPO" checkout -q -b side; printf 'side\n' > "$REPO/m.md"; g -C "$REPO" commit -qam "side" --no-verify
g -C "$REPO" checkout -q gaps; printf 'main\n' > "$REPO/m.md"; g -C "$REPO" commit -qam "main side" --no-verify
g -C "$REPO" merge -q side > /dev/null 2>&1; printf '%s\n' "$LEAK" > "$REPO/m.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "merge" --no-verify
expect blocked "pre-push: text only a merge commit adds is judged" -- -C "$REPO" push -q origin gaps
drop
g -C "$REPO" checkout -q -B side2; printf 's\n' > "$REPO/s2.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "side2" --no-verify
g -C "$REPO" checkout -q gaps; g -C "$REPO" merge -q --no-ff --no-commit side2 > /dev/null 2>&1; printf 'x\000y\n%s\n' "$LEAK" > "$REPO/evil.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "merge2" --no-verify
expect blocked "pre-push: a binary-looking file only a merge adds is judged" -- -C "$REPO" push -q origin gaps
drop
g -C "$REPO" tag -a leaky -m "built at /home/$ID_USER/x"
expect blocked "pre-push: an annotated tag's message is judged" -- -C "$REPO" push -q origin leaky
g -C "$REPO" tag -a outer -m "clean" leaky
expect blocked "pre-push: a tag of a tag is judged" -- -C "$REPO" push -q origin outer
g -C "$REPO" tag blobtag "$(printf '%s\n' "$LEAK" | g -C "$REPO" hash-object -w --stdin)"
expect blocked "pre-push: a tag on a bare file is judged" -- -C "$REPO" push -q origin blobtag
printf '%s\n' "$LEAK" > "$REPO/f.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "leak" --no-verify; printf 'gone\n' > "$REPO/m2.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "m2" --no-verify
SHA="$(g -C "$REPO" rev-parse HEAD:m2.md)"; mv "$REPO/.git/objects/${SHA%"${SHA#??}"}/${SHA#??}" "$WORK/kept"
expect blocked "pre-push: a damaged history is refused, not half read" -- -C "$REPO" push -q origin gaps
mv "$WORK/kept" "$REPO/.git/objects/${SHA%"${SHA#??}"}/${SHA#??}"; drop
g -C "$REPO" tag -a clean -m "a clean tag"
expect ok "pre-push: a clean annotated tag passes" -- -C "$REPO" push -q origin clean
git clone -q -b gaps "$ORIGIN" "$WORK/other"
( cd "$WORK/other" && git -c user.name=o -c user.email=o -c core.hooksPath=/dev/null commit -q --allow-empty -m "elsewhere" && git -c core.hooksPath=/dev/null push -q origin gaps )
printf '%s\n' "$LEAK" > "$REPO/f.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "forced" --no-verify
g -C "$REPO" fetch -q origin; g -C "$REPO" reset -q --hard "@{upstream}"; g -C "$REPO" checkout -q main 2>/dev/null || g -C "$REPO" checkout -q master
printf '%s\n' "$LEAK" > "$REPO/pub.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "published" --no-verify; g -C "$REPO" push -q origin HEAD --no-verify
g -C "$REPO" checkout -q gaps; g -C "$REPO" merge -q --no-edit - > /dev/null 2>&1
expect ok "pre-push: commits the remote already has are not judged again" -- -C "$REPO" push -q origin gaps
printf '%s\n' "$LEAK" > "$REPO/f.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "own" --no-verify
expect blocked "pre-push: the branch's own commit still is" -- -C "$REPO" push -q origin gaps
g -C "$REPO" reset -q --hard "@{upstream}"
( cd "$WORK/other" && git pull -q && git -c user.name=o -c user.email=o -c core.hooksPath=/dev/null commit -q --allow-empty -m "elsewhere 2" && git -c core.hooksPath=/dev/null push -q origin gaps )
printf '%s\n' "$LEAK" > "$REPO/f.md"; g -C "$REPO" add -A; g -C "$REPO" commit -q -m "forced" --no-verify
expect blocked "pre-push: forcing over a tip this clone never fetched is judged" -- -C "$REPO" push -q --force origin gaps
drop

echo "githooks_test: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
