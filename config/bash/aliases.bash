alias ll='ls -alF'
alias la='ls -A'
alias l='ls -CF'

# Ferramentas opcionais: só entram em ação se estiverem instaladas.
if command -v batcat >/dev/null; then alias bat='batcat'; fi
if command -v lazygit >/dev/null; then alias lg='lazygit'; fi
if command -v zoxide >/dev/null; then eval "$(zoxide init bash)"; fi
if command -v fzf >/dev/null; then
    if fzf --bash >/dev/null 2>&1; then
        eval "$(fzf --bash)"
    elif [ -f /usr/share/doc/fzf/examples/key-bindings.bash ]; then
        . /usr/share/doc/fzf/examples/key-bindings.bash
    fi
fi
