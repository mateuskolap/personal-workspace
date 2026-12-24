# Gerado pelo ws. Ele reescreve este arquivo: ponha o que é seu em ~/.bashrc.local.
# Só o PATH, em sh puro, porque o ~/.profile também usa este arquivo.

# Põe uma pasta no começo do PATH, mesmo que ela já esteja em outra posição.
ws_path() {
    [ -d "$1" ] || return 0
    _ws=":$PATH:"
    while case "$_ws" in *":$1:"*) true ;; *) false ;; esac; do
        _ws="${_ws%%":$1:"*}:${_ws#*":$1:"}"
    done
    _ws="${_ws#:}"
    PATH="$1:${_ws%:}"
    unset _ws
}

ws_path "$HOME/go/bin"
ws_path /usr/local/go/bin
ws_path "$HOME/.composer/vendor/bin"
ws_path "$HOME/.config/composer/vendor/bin"
ws_path "$HOME/.cargo/bin"
ws_path "$HOME/.laravel/bin"
[ -n "${NVM_BIN:-}" ] && ws_path "$NVM_BIN"
ws_path "$HOME/.local/bin"
ws_path "$HOME/.local/share/ws/bin"
ws_path "$HOME/.local/share/ws/shims"
export PATH
