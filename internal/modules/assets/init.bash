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

# No Limux, o primeiro terminal aberto na pasta pessoal pergunta em que você vai
# trabalhar. Espera o prompt, quando o resto do ~/.bashrc já montou o PATH.
if [ -n "${LIMUX_SURFACE_ID:-}" ] && [ -z "${BASH_EXECUTION_STRING:-}" ] && [ "$PWD" = "$HOME" ]; then
    _ws_ai_start() { _ws_ai_start() { :; }; ws ai --start; }
    PROMPT_COMMAND+=(_ws_ai_start)
fi
