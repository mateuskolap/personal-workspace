#!/usr/bin/env bash
# Gerado pelo ws. Roda o "npm run dev" de um site, já na pasta dele.
export NVM_DIR="${NVM_DIR:-$HOME/.nvm}"
if [ -s "$NVM_DIR/nvm.sh" ]; then
    . "$NVM_DIR/nvm.sh"
    if [ -f .nvmrc ]; then nvm use; fi
fi
. "$HOME/.config/ws/env.sh"
exec npm run dev -- "$@"
