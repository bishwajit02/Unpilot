# Unpilot shell defaults for login shells in the sandbox terminal.

# Shell integration (OSC 133): marks prompt/command boundaries so the
# terminal can show exit-code badges and jump between commands (§7).
if [ -n "$BASH_VERSION" ]; then
  __unpilot_prompt() {
    local code=$?
    printf '\033]133;D;%s\007\033]133;A\007' "$code"
  }
  PROMPT_COMMAND="__unpilot_prompt${PROMPT_COMMAND:+;$PROMPT_COMMAND}"
  PS1='\[\033[01;32m\]\u@unpilot\[\033[00m\]:\[\033[01;34m\]\w\[\033[00m\]\$ \[\033]133;B\007\]'
  PS0='\033]133;C\007'
  alias ls='ls --color=auto'
  alias ll='ls -alF'
fi

export EDITOR=vim
export PATH="$HOME/.local/bin:$PATH"
cd /workspace 2>/dev/null || true
