# Gerado pelo ws. Ele reescreve este arquivo: ponha o que é seu em ~/.bashrc.local.

export NVM_DIR="${NVM_DIR:-$HOME/.nvm}"
if ! declare -F nvm >/dev/null && [ -s "$NVM_DIR/nvm.sh" ]; then
    . "$NVM_DIR/nvm.sh"
    [ -s "$NVM_DIR/bash_completion" ] && . "$NVM_DIR/bash_completion"
fi

. "$HOME/.config/ws/env.sh"

for _ws_file in "$HOME/.config/ws/prompt.bash" "$HOME/.config/ws/aliases.bash" "$HOME/.bashrc.local"; do
    [ -f "$_ws_file" ] && . "$_ws_file"
done
unset _ws_file
