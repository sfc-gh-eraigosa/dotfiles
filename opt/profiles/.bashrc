# shellcheck shell=bash
# ~/.bashrc: executed by bash(1) for non-login shells.

# Fall back to a locale this host has when ssh forwarded one it never generated
# (LC_ALL / LC_CTYPE / LANG) — see ~/.locale.sh. Plain POSIX sh, so dash reading
# .profile at a GUI login is safe; a working locale costs one `locale` call.
[ -f "$HOME/.locale.sh" ] && . "$HOME/.locale.sh" && locale_fallback -q

# Detect if we're in VSCode/Cursor terminal
if [[ "$TERM_PROGRAM" == "vscode" ]] || [[ "$TERM_PROGRAM" == "cursor" ]] || [[ -n "$VSCODE_PID" ]] || [[ -n "$CURSOR_PID" ]]; then
    export EDITOR_TERMINAL=true
else
    export EDITOR_TERMINAL=false
fi

# Daily maintenance (bash) - align with zsh once-per-day behavior
DOTFILES_DAILY_CACHE_DIR="${XDG_CACHE_HOME:-$HOME/.cache}/dotfiles"
DOTFILES_DAILY_STAMP_FILE="${DOTFILES_DAILY_CACHE_DIR}/daily_maintenance.stamp"
dotfiles_should_run_daily() {
    [ -d "${DOTFILES_DAILY_CACHE_DIR}" ] || mkdir -p "${DOTFILES_DAILY_CACHE_DIR}"
    [ -f "${DOTFILES_DAILY_STAMP_FILE}" ] || return 0
    local now mtime
    now=$(date +%s)
    if mtime=$(stat -f %m "${DOTFILES_DAILY_STAMP_FILE}" 2>/dev/null); then
        :
    else
        mtime=$(stat -c %Y "${DOTFILES_DAILY_STAMP_FILE}" 2>/dev/null || echo 0)
    fi
    [ $(( now - mtime )) -ge 86400 ]
}
dotfiles_touch_daily() {
    : > "${DOTFILES_DAILY_STAMP_FILE}" 2>/dev/null || touch "${DOTFILES_DAILY_STAMP_FILE}" 2>/dev/null
}
dotfiles_run_daily_maintenance() {
    # Pull the latest repos
    if [ -f "${HOME}/.gitrepos" ] ; then
      (
        cd "${HOME}" || exit 0
        [ -d "${HOME}/.git" ] && \
          GIT_TERMINAL_PROMPT=0 git pull origin "$(git branch | grep -F '*' | awk '{print $2}')" 2>/dev/null
        GIT_TERMINAL_PROMPT=0 "${HOME}/.gitrepos" > /dev/null 2>&1
      )
    fi
    # Load SF aliases (can be slow)
    if command -v sf >/dev/null 2>&1 ; then
      eval "$(sf aliases)"
    fi
}
if [[ "$EDITOR_TERMINAL" == "false" ]]; then
    if dotfiles_should_run_daily; then
        dotfiles_touch_daily
        dotfiles_run_daily_maintenance &
    fi
fi

# Skip debug output in editor terminals
if [[ "$EDITOR_TERMINAL" == "false" ]]; then
    echo executing bashrc
fi

# Expensive repo update moved to daily maintenance above

if [ -f $HOME/.goenv.sh ]; then
    . $HOME/.goenv.sh
fi

if [ -f ~/.bash_aliases ]; then
    . ~/.bash_aliases
fi

# Fix Docker permissions if needed (Linux only)
if [[ "$(uname -s)" == "Linux" ]] && [[ "$EDITOR_TERMINAL" == "false" ]]; then
  if [ -S /var/run/docker.sock ] && [ ! -w /var/run/docker.sock ]; then
    echo "Fixing Docker socket permissions (sudo chmod 666 /var/run/docker.sock)..."
    sudo chmod 666 /var/run/docker.sock 2>/dev/null
  fi
fi

# see /usr/share/doc/bash/examples/startup-files (in the package bash-doc)
# for examples

# If not running interactively, don't do anything
case $- in
    *i*) ;;
      *) return;;
esac

# don't put duplicate lines or lines starting with space in the history.
# See bash(1) for more options
HISTCONTROL=ignoreboth

# append to the history file, don't overwrite it
if [ ! -z "$(shopt -p|grep shopt)" ] ; then
    shopt -s histappend
fi

# for setting history length see HISTSIZE and HISTFILESIZE in bash(1)
HISTSIZE=1000
HISTFILESIZE=2000

# check the window size after each command and, if necessary,
# update the values of LINES and COLUMNS.
if [ ! -z "$(shopt -p|grep shopt)" ] ; then
    shopt -s checkwinsize
fi

# If set, the pattern "**" used in a pathname expansion context will
# match all files and zero or more directories and subdirectories.
#shopt -s globstar

# make less more friendly for non-text input files, see lesspipe(1)
[ -x /usr/bin/lesspipe ] && eval "$(SHELL=/bin/sh lesspipe)"

# set variable identifying the chroot you work in (used in the prompt below)
if [ -z "${debian_chroot:-}" ] && [ -r /etc/debian_chroot ]; then
    debian_chroot=$(cat /etc/debian_chroot)
fi

# set a fancy prompt (non-color, unless we know we "want" color)
case "$TERM" in
    xterm-color) color_prompt=yes;;
esac

# uncomment for a colored prompt, if the terminal has the capability; turned
# off by default to not distract the user: the focus in a terminal window
# should be on the output of commands, not on the prompt
#force_color_prompt=yes

if [ -n "$force_color_prompt" ]; then
    if [ -x /usr/bin/tput ] && tput setaf 1 >&/dev/null; then
	# We have color support; assume it's compliant with Ecma-48
	# (ISO/IEC-6429). (Lack of such support is extremely rare, and such
	# a case would tend to support setf rather than setaf.)
	color_prompt=yes
    else
	color_prompt=
    fi
fi

if [ "$color_prompt" = yes ]; then
    PS1='${debian_chroot:+($debian_chroot)}\[\033[01;32m\]\u@\h\[\033[00m\]:\[\033[01;34m\]\w\[\033[00m\]\$ '
else
    PS1='${debian_chroot:+($debian_chroot)}\u@\h:\w\$ '
fi
unset color_prompt force_color_prompt

# If this is an xterm set the title to user@host:dir
case "$TERM" in
xterm*|rxvt*)
    PS1="\[\e]0;${debian_chroot:+($debian_chroot)}\u@\h: \w\a\]$PS1"
    ;;
*)
    ;;
esac



# enable programmable completion features (you don't need to enable
# this, if it's already enabled in /etc/bash.bashrc and /etc/profile
# sources /etc/bash.bashrc).
if [ ! -z "$(shopt -p|grep shopt)" ] ; then
    if ! shopt -oq posix; then
      if [ -f /usr/share/bash-completion/bash_completion ]; then
        . /usr/share/bash-completion/bash_completion
      elif [ -f /etc/bash_completion ]; then
        . /etc/bash_completion
      fi
    fi
fi

export GIT_PS1_SHOWDIRTYSTATE=1 GIT_PS1_SHOWSTASHSTATE=1 GIT_PS1_SHOWUNTRACKEDFILES=1 GIT_PS1_SHOWUPSTREAM=verbose GIT_PS1_SHOWUPSTREAM=verbose GIT_PS1_SHOWCOLORHINTS=true
#AGM function
# disable this
# . ~/opt/bin/agm.sh
if [ -f ~/.local/lib/python2.7/site-packages/powerline/bindings/bash/powerline.sh ]; then
  source ~/.local/lib/python2.7/site-packages/powerline/bindings/bash/powerline.sh
fi

# The next line updates PATH for the Google Cloud SDK.
if [ -f ~/google-cloud-sdk/path.bash.inc ]; then
    source ~/google-cloud-sdk/path.bash.inc
fi

# The next line enables bash completion for gcloud.
if [ -f ~/google-cloud-sdk/completion.bash.inc ]; then
    source ~/google-cloud-sdk/completion.bash.inc
fi

# needed for shellcheck
if [ -f ~/.cabal/bin ] ; then
    export PATH="${PATH}:~/.cabal/bin"
fi

# sshd run moved to install.sh for manual setup
# if [ -f ~/.sshd.env ] ; then
#     # using this on chroot for chromeos
#     # sudo /usr/sbin/sshd -D & 
#     . ~/opt/bin/sshd_run.sh
# else
#     echo "no sshd at login, echo 'SSHD_LOGIN=true'> ~/.sshd.env to enable"
# fi
if [ -f ~/.ora.java.env ] ; then
    . $HOME/.ora.java.env
fi

# mounting git repos across files systems , specifically the crouton use case
export GIT_DISCOVERY_ACROSS_FILESYSTEM=1

export PATH="$PATH:$HOME/.rvm/bin" # Add RVM to PATH for scripting
export PATH="$HOME/.cargo/bin:$PATH"

# press and hold for vim
if [[ "$OSTYPE" == "darwin"* ]] ; then
    defaults write com.microsoft.VSCode ApplePressAndHoldEnabled -bool false
fi

# pyenv setup with conditional loading
[ -d "$HOME/.pyenv/bin" ] && export PATH="$HOME/.pyenv/bin:$PATH"
if command -v pyenv 1>/dev/null 2>&1; then
    export PYENV_ROOT="$HOME/.pyenv"
    
    if [[ "$EDITOR_TERMINAL" == "true" ]]; then
        # Fast loading - just add shims to PATH
        export PATH="$PYENV_ROOT/shims:$PATH"
    else
        # Full pyenv initialization
        # --no-rehash, then the shim rehash in the background: the shims are
        # still rewritten at every shell start, but the prompt does not wait
        # for it. pyenv's rehash only adds and replaces shims. rbenv's can
        # delete them all first, so rbenv below still waits; goenv
        # (~/.goenv.sh) checks first.
        eval "$(pyenv init - --no-rehash)"
        ( command pyenv rehash >/dev/null 2>&1 & )
    fi
fi

# rbenv setup
[ -d "$HOME/.rbenv/bin" ] && export PATH="$HOME/.rbenv/bin:$PATH"
if command -v rbenv 1>/dev/null 2>&1; then
    eval "$(rbenv init -)"
fi

# source any secrets
if [ -f ~/.secrets.env ] ; then
    source ~/.secrets.env
fi

test -f $HOME/.rbenv/shims/gh && $HOME/.rbenv/shims/gh

# /usr/local/bin
export PATH="$PATH:/usr/local/bin"

# ~/.local/bin just ahead of the system and Nix folders, in every shell (.profile does it
# for login shells only): a tool installed there may wrap or replace a system one.
# What is already ahead of them, such as ~/opt/bin, stays ahead.
_local_bin_first() {
  local rest="$PATH:" out="" dir="" placed=""
  while [ -n "$rest" ]; do
    dir="${rest%%:*}"
    rest="${rest#*:}"
    case "$dir" in
      "$HOME/.local/bin")
        [ -z "$placed" ] && return 0
        continue
        ;;
      "$HOME/.nix-profile/bin"|/nix/var/nix/profiles/default/bin|/usr/local/bin|/usr/bin|/bin)
        [ -z "$placed" ] && out="$out:$HOME/.local/bin" && placed=1
        ;;
    esac
    out="$out:$dir"
  done
  [ -z "$placed" ] && out=":$HOME/.local/bin$out"
  export PATH="${out#:}"
}
_local_bin_first
unset -f _local_bin_first

# NVM setup with conditional loading for performance
export NVM_DIR="$HOME/.nvm"
if [[ "$EDITOR_TERMINAL" == "true" ]]; then
    # Fast loading - just add node to PATH if available
    if [ -d "$NVM_DIR/versions/node" ]; then
        _nvm_node_latest=$(ls "$NVM_DIR/versions/node" | tail -1)
        export PATH="$NVM_DIR/versions/node/$_nvm_node_latest/bin:$PATH"
    fi
else
    # Full NVM initialization
    # >>> nvm-lazy (identical in opt/profiles/.bashrc and the profile
    # antigravity_install.sh writes; nvm_lazy_test.sh holds them equal)
    # nvm.sh is about 4,500 lines. Reading it cost 0.2-0.5 s per shell on a Pi 5
    # (seconds when the SD card had to be read), and a zsh login shell read it
    # twice (~/.profile, then ~/.zshrc). So bash and zsh read it on first use:
    # `nvm`, and `nvm_ls` (what nvm's tab completion calls), are stubs that read
    # nvm.sh, still with --no-use, and then run the real function. Once nvm is
    # loaded (nvm_version exists) the stubs are not put back.
    # Any other shell (dash, at a GUI login) reads it now, as before. dash's `.`
    # passes no arguments, so --no-use never applied there and nvm has always run
    # `nvm use default` at a GUI login: the desktop's NVM_BIN and PATH come from
    # that, and it happens once per login, not per shell.
    if [ -s "$NVM_DIR/nvm.sh" ] && ! command -v nvm_version >/dev/null 2>&1; then
        if [ -n "${BASH_VERSION-}${ZSH_VERSION-}" ]; then
            _nvm_lazy() {
                unset -f nvm nvm_ls
                [ -s "$NVM_DIR/nvm.sh" ] || return 127
                \. "$NVM_DIR/nvm.sh" --no-use
            }
            nvm() { _nvm_lazy && nvm "$@"; }
            nvm_ls() { _nvm_lazy && nvm_ls "$@"; }
        else
            \. "$NVM_DIR/nvm.sh" --no-use
        fi
    fi
    # <<< nvm-lazy
    # >>> nvm-default-node (identical in opt/profiles/.bashrc and the profile
    # antigravity_install.sh writes; nvm_default_node_test.sh holds them equal)
    # --no-use leaves nvm's default version off PATH, and with it `npm` and every
    # npm-installed CLI (claude, gws): "command not found" on a fresh Pi, where
    # nvm's is the only node, and on hosts with an OS node too, because the CLIs
    # live in nvm's bin. Put that bin on PATH directly: no `nvm use`, so the
    # start-up saving stays. It goes first when there is no other node, and last
    # when there is one (Homebrew, nodenv, apt), so that node keeps winning.
    case ":$PATH:" in
        *":$NVM_DIR/versions/node/"*) ;;                              # already there (nested shell)
        *)
            if [ -d "$NVM_DIR/versions/node" ]; then
                _nvm_default=""
                [ -r "$NVM_DIR/alias/default" ] && read -r _nvm_default < "$NVM_DIR/alias/default"
                # Follow the alias files with builtins, as nvm does (default -> lts/* ->
                # lts/krypton -> v24.18.0), so the usual `lts/*` default needs no nvm:
                # asking it meant reading nvm.sh at every shell start after all.
                for _nvm_hop in 1 2 3 4; do
                    case "$_nvm_default" in
                        ""|v[0-9]*) break ;;
                    esac
                    [ -r "$NVM_DIR/alias/$_nvm_default" ] || break
                    read -r _nvm_default < "$NVM_DIR/alias/$_nvm_default" || break
                done
                unset _nvm_hop
                case "$_nvm_default" in
                    v[0-9]*) ;;                                           # an exact version
                    *) _nvm_default=$(nvm version default 2>/dev/null || true) ;;   # node, 24, a chain that ends nowhere: ask nvm
                esac
                if [ -n "$_nvm_default" ] && [ -x "$NVM_DIR/versions/node/$_nvm_default/bin/node" ]; then
                    if command -v node >/dev/null 2>&1; then
                        PATH="$PATH:$NVM_DIR/versions/node/$_nvm_default/bin"
                    else
                        PATH="$NVM_DIR/versions/node/$_nvm_default/bin:$PATH"
                    fi
                    export PATH
                fi
                unset _nvm_default
            fi
            ;;
    esac
    # <<< nvm-default-node
    [ -s "$NVM_DIR/bash_completion" ] && \. "$NVM_DIR/bash_completion"  # This loads nvm bash_completion
fi

if [ -f /home/linuxbrew/.linuxbrew/bin/brew ] ; then
    eval "$(/home/linuxbrew/.linuxbrew/bin/brew shellenv)"
fi

# SF aliases load moved to daily maintenance above


# OpenClaw Integration
[ -f "$HOME/.openclaw.sh" ] && source "$HOME/.openclaw.sh"

# OpenClaw Completion
command -v openclaw >/dev/null && source <(openclaw completion --shell bash)

# htop wrapper: graph-filled header, top processes only (gff install.tools.htop-fit)
[ -f "${XDG_CONFIG_HOME:-$HOME/.config}/htop/htop-fit.sh" ] && . "${XDG_CONFIG_HOME:-$HOME/.config}/htop/htop-fit.sh"

# tmux aliases
# Added by tmux-mgr
[ -f ${HOME}/.config/tmux-mgr/aliases.sh ] && source ${HOME}/.config/tmux-mgr/aliases.sh

# Antigravity CLI helpers: agy() wrapper with tmux auto-anchor
[ -f "${HOME}/.config/antigravity/aliases.sh" ] && . "${HOME}/.config/antigravity/aliases.sh"

# Claude Code CLI helpers: claude (wrapper) and claude-config (yolo/remote on/off)
[ -f "${HOME}/.config/claude/aliases.sh" ] && . "${HOME}/.config/claude/aliases.sh"
# Grok Build CLI helpers: grok (wrapper) and grok-config (yolo on/off, doctor)
[ -f "${HOME}/.config/grok/aliases.sh" ] && . "${HOME}/.config/grok/aliases.sh"

# Machine-local overrides — NOT committed to dotfiles. External tools
# (e.g. clawdad's OpenClaw shell integration) append here instead of
# editing this managed file. Mirrors the .zshrc.local hook in .zshrc.
# Keep this LAST so local settings win.
[ -f "$HOME/.bashrc.local" ] && source "$HOME/.bashrc.local"
