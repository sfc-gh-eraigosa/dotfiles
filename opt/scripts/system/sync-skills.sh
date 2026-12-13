#!/bin/bash
# sync-skills.sh - Synchronizes all AI agent skills and builds associated binaries.

set -e

# Determine the root of the dotfiles repository
# Portable replacement for `readlink -f "$0"` (GNU-only; absent on macOS/BSD):
# `cd ... && pwd -P` resolves symlinks (like ~/opt) to the physical script dir.
SCRIPT_DIR="$(cd -- "$(dirname -- "$0")" >/dev/null 2>&1 && pwd -P)"
BASE_DIR="$(cd "$SCRIPT_DIR/../../.." && pwd -P)"

# Destinations that receive the synced skills. Antigravity CLI (agy) reads
# ~/.gemini/config/skills (its global customization root); Claude Code reads
# ~/.claude/skills; Grok Build reads ~/.grok/skills when install.ai.grok is on
# (the default). The SKILL.md format is shared, so the single discovery pass
# below links every skill into each destination. install_antigravity_skills.sh,
# install_claude_skills.sh, and install_grok_skills.sh handle assistant-specific
# config; this script owns the skill links.
SKILLS_DESTS=("${HOME}/.gemini/config/skills" "${HOME}/.claude/skills")
# Grok Build reads ~/.grok/skills (same SKILL.md format; it also scans
# ~/.claude/skills by default and dedupes by name, so a skill linked in both
# places is harmless). On by default with install.ai.grok; an exact false skips it.
# shellcheck source=../../lib/gff.sh
[ -f "$BASE_DIR/opt/lib/gff.sh" ] && . "$BASE_DIR/opt/lib/gff.sh"
# Fail-open: missing gff, or any value but exact false, links ~/.grok/skills.
# Run from install.sh the GFF_* flags are already exported; run by hand (the
# sync-skills alias, make claude-install), read them from gff like sync-plugins
# does. SYNC_SKILLS_GFF_EXPORT=0 skips this (tests set GFF_* themselves).
if [ "${SYNC_SKILLS_GFF_EXPORT:-1}" != "0" ] && ! env | grep -q '^GFF_' && command -v gff >/dev/null 2>&1; then
    set -a
    eval "$( (cd "$BASE_DIR" && gff export --shell) 2>/dev/null)"
    set +a
fi
if ! type gff_on >/dev/null 2>&1 || gff_on install.ai.grok; then
    SKILLS_DESTS+=("${HOME}/.grok/skills")
fi

show_help() {
    echo "Usage: sync-skills [FLAGS]"
    echo ""
    echo "Synchronizes agent skills from the dotfiles repository into"
    # shellcheck disable=SC2088 # literal tilde paths shown in help text, not meant to expand
    echo "~/.gemini/config/skills (Antigravity CLI), ~/.claude/skills (Claude Code) and"
    # shellcheck disable=SC2088 # literal tilde path shown in help text, not meant to expand
    echo "~/.grok/skills (Grok Build; skipped when gff install.ai.grok is false)."
    echo ""
    echo "Flags:"
    echo "  --build     Build associated binaries (gss, tmux-mgr, wol, gsl) while syncing."
    echo "  --help      Show this help message."
    echo ""
}

BUILD=false
for arg in "$@"; do
  case $arg in
    --build)
      BUILD=true
      shift
      ;;
    --help)
      show_help
      exit 0
      ;;
  esac
done

echo "Synchronizing AI agent skills..."
for dest_root in "${SKILLS_DESTS[@]}"; do
    mkdir -p "$dest_root"
done

# Function to safely create a symlink for a skill
link_skill() {
    local src="$1"
    local dest="$2"

    if [ ! -d "$src" ]; then
        return
    fi

    # Remove trailing slash if any
    src="${src%/}"

    if [ -L "$dest" ]; then
        if [ "$(readlink "$dest")" = "$src" ]; then
            return
        fi
        rm "$dest"
    elif [ -e "$dest" ]; then
        echo "    Warning: $dest exists but is not a symlink. Moving to $dest.bak"
        mv "$dest" "$dest.bak"
    fi

    echo "    Linking $(basename "$dest") -> $src"
    ln -s "$src" "$dest"
}

# A skill whose SKILL.md frontmatter has `metadata:` with an indented
# `gff: <flag>` is gated by that flag. Fail-open like install.ai.grok: gated off
# ONLY when the flag is exactly false; a missing gff, a missing flag, a file
# without frontmatter or any other value leaves the skill linked.
skill_gated_off() {
    local key
    [ -f "${1%/}/SKILL.md" ] || return 1
    key=$(awk 'NR == 1 && !/^---[[:space:]]*$/ { exit }
        NR > 1 && /^---[[:space:]]*$/ { exit }
        /^metadata:/ { m = 1; next }
        /^[^[:space:]]/ { m = 0 }
        m && /^[[:space:]]+gff:/ { sub(/^[[:space:]]+gff:[[:space:]]*/, ""); sub(/[[:space:]]+#.*$/, ""); gsub(/["\047[:space:]]/, ""); print; exit }' "${1%/}/SKILL.md")
    [ -n "$key" ] && type gff_on >/dev/null 2>&1 && ! gff_on "$key"
}

# Link a skill (by basename) into every destination in SKILLS_DESTS, or, when
# its gff flag is exactly false, skip it and remove the link made earlier: a
# symlink to this source, or to <name> under an ai/skills, src or sdk tree of
# another checkout. A real directory is left alone; a link elsewhere is kept, with a warning.
link_skill_all() {
    local src="$1"
    local name="$2"
    local dest_root target
    if skill_gated_off "$src"; then
        for dest_root in "${SKILLS_DESTS[@]}"; do
            [ -L "$dest_root/$name" ] || continue
            target=$(readlink "$dest_root/$name")
            case "$target" in
                "${src%/}"|*/ai/skills/"$name"|*/src/"$name"|*/sdk/"$name")
                    rm "$dest_root/$name"
                    echo "    Removed $name from $dest_root (gff flag is false)" ;;
                *) echo "    Warning: $dest_root/$name -> $target is still linked (not a link to this skill)" ;;
            esac
        done
        echo "    Skipping $name (gff flag in its SKILL.md is false)"
        return
    fi
    for dest_root in "${SKILLS_DESTS[@]}"; do
        link_skill "$src" "$dest_root/$name"
    done
}

# Function to build a component if build.sh exists
build_component() {
    local dir="$1"
    local name="$2"
    if [[ "$BUILD" == "true" ]] && [[ -f "$dir/build.sh" ]]; then
        echo "Building $name..."
        (cd "$dir" && bash build.sh)
    fi
}

# 1. Component Builds (for tools with source code)
# Explicitly build known binaries if --build is passed
for component in "gss" "tmux-mgr" "wol" "gsl"; do
    # Go modules are migrating src/ -> sdk/; prefer sdk/, fall back to src/.
    for root in "sdk" "src"; do
        if [ -d "$BASE_DIR/$root/$component" ]; then
            build_component "$BASE_DIR/$root/$component" "$component"
            break
        fi
    done
done

# 2. Dynamic Skill Discovery
echo "Discovering and linking skills..."

# A. Skills in src/ and sdk/ (either a 'skill/' subdirectory or a top-level 'SKILL.md')
# We look for {src,sdk}/*/skill/ or {src,sdk}/*/SKILL.md (the sdk/ glob is inert if absent).
for dir in "$BASE_DIR/src"/*/ "$BASE_DIR/sdk"/*/; do
    [ -d "$dir" ] || continue
    name=$(basename "$dir")
    
    # Priority 1: 'skill/' subdirectory (like sdk/gss/skill)
    if [ -d "${dir}skill" ]; then
        # Map specific names if needed, otherwise use the directory name
        dest_name="$name"
        case "$name" in
            gss) dest_name="git-safe-sync" ;;
            tmux-mgr) dest_name="tmux" ;;
            gsl) dest_name="gsl-status" ;;
        esac
        link_skill_all "${dir}skill" "$dest_name"
    # Priority 2: 'SKILL.md' file in the directory (like src/ssh-host-finder/SKILL.md)
    elif [ -f "${dir}SKILL.md" ]; then
        link_skill_all "$dir" "$name"
    fi
done

# B. Generic AI skills from ai/skills/
if [ -d "$BASE_DIR/ai/skills" ]; then
    for skill_dir in "$BASE_DIR/ai/skills"/*/; do
        [ -d "$skill_dir" ] || continue
        skill_name=$(basename "$skill_dir")
        if [ -f "${skill_dir}SKILL.md" ]; then
            link_skill_all "$skill_dir" "$skill_name"
        fi
    done
fi

# 3. Repo-wide skills from .agents/skills (agy's workspace customization
# root; if any)
if [ -d "$BASE_DIR/.agents/skills" ]; then
    for skill_dir in "$BASE_DIR/.agents/skills"/*/; do
        [ -d "$skill_dir" ] || continue
        skill_name=$(basename "$skill_dir")
        if [ -f "${skill_dir}SKILL.md" ]; then
            link_skill_all "$skill_dir" "$skill_name"
        fi
    done
fi

# Cleanup broken symlinks in every destination
for dest_root in "${SKILLS_DESTS[@]}"; do
    if [ -d "$dest_root" ]; then
        echo "  Cleaning up broken links in $dest_root..."
        find "$dest_root" -type l ! -exec test -e {} \; -delete
    fi
done

echo "Skill synchronization complete."
