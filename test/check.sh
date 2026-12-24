#!/usr/bin/env bash
# Roda dentro da máquina de teste, como usuário comum. Chamado por
# container.sh e vm.sh.
set -uo pipefail
cd ~/personal-workspace
fails=0
ok() { echo "PASSOU  $1"; }
bad() { echo "FALHOU  $1"; fails=$((fails + 1)); }
# Cada verificação abre um Bash interativo novo, como um terminal de verdade.
check() {
    local out
    out=$(bash -ic "$2" 2>&1)
    local code=$?
    out=$(grep -vE '^bash: (cannot set terminal process group|no job control|warning: setlocale)' <<<"$out")
    if [ "$code" -eq 0 ] && [[ $out =~ $3 ]]; then ok "$1"; else bad "$1: $(tail -n5 <<<"$out")"; fi
}
want() { [[ " $MODS " == *" $1 "* ]]; }

./install.sh help >/dev/null || { bad "install.sh"; exit 1; }
ok "install.sh"
ws=~/.local/bin/ws
if ! command -v git >/dev/null; then bad "git"; fi
git config --global user.name Teste
git config --global user.email teste@example.com

$ws install $MODS --yes || bad "ws install"
second=$($ws install $MODS --yes 2>&1) || bad "segunda execução terminou com erro"
if grep -qE '^  [✓✗] ' <<<"$second"; then
    bad "a segunda execução mudou algo:"
    echo "$second"
else
    ok "a segunda execução não muda nada"
fi

check "ws no PATH" 'command -v ws' "$HOME/.local/bin/ws"
if want php; then
    check "PHP 8.4 é o padrão" 'php -r "echo PHP_VERSION;"' '^8\.4\.'
    check "Composer usa o PHP do ws" 'composer --version' 'PHP version 8\.4'
    check "extensões" 'php -m' 'redis'
    bash -ic 'ws php use 8.3' >/dev/null 2>&1
    check "ws php use 8.3" 'php -r "echo PHP_VERSION;"' '^8\.3\.'
    bash -ic 'ws php use 8.5' >/dev/null 2>&1
    check "ws php use 8.5" 'php -v' 'PHP 8\.5\..*OPcache'
    check ".php-version" 'mkdir -p ~/p/sub && cd ~/p && ws php pin 8.3 && cd sub && php -r "echo PHP_VERSION;"' '8\.3\.[0-9]+$'
    check "instalar extensão" 'ws php ext 8.4 xdebug >/dev/null && WS_PHP=8.4 php -m' 'xdebug'
    check "remover extensão" 'ws php ext 8.4 -xdebug >/dev/null && ! WS_PHP=8.4 php -m | grep -qi xdebug && echo foi' 'foi'
    bash -ic 'ws php use 8.4' >/dev/null 2>&1
fi
want node && check "Node" 'node --version' '^v24\.'
want laravel && check "Laravel CLI" 'laravel --version' 'Laravel CLI'
want laravel && check "Laravel LSP" 'command -v laravel-lsp' 'laravel-lsp'
want python && check "Python" 'python --version' '^Python 3\.14'
want go && check "Go" 'go version' 'go1\.'
want rust && check "Rust" 'cargo clippy --version && rustfmt --version && rust-analyzer --version' 'rust-analyzer'
want claude && check "Claude Code" 'claude --version' 'Claude Code'
want claude && check "RTK" 'rtk gain' '.'
want claude && check "hook do RTK" 'echo "{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"git status\"}}" | rtk hook claude' 'rtk git status'
want vscode && check "extensões do VS Code" 'code --list-extensions' 'aura-spirit-dracula'
want vscode && check "settings do VS Code" 'cat ~/.config/Code/User/settings.json' 'Aura Dracula Spirit'
want limux && check "Limux" 'limux --help' '.'
want limux && check "avisos do Claude" 'cat ~/.claude/settings.json' 'limux.*'
want limux && check "assistente no botão +" 'cat ~/.config/limux/settings.json' 'ws ai'
want limux && check "ws ai recusa o que não é Git" '! script -qec "ws ai /tmp" /dev/null' 'não é um repositório Git'
want font && check "Operator Mono" 'fc-list' 'Operator Mono Lig'
want terminal && check "prompt" 'echo "$PS1"' '📁'
want tools && check "ferramentas" 'type lg bat z && command -v fzf eza delta' 'delta'
want docker && check "Docker" 'sg docker -c "docker run --rm hello-world"' 'Hello from Docker'
want postman && check "Postman" 'snap list postman' 'postman'
if want db; then
    check "MySQL 8.4" 'sg docker -c "docker exec ws-mysql mysql -uroot -Ne \"create database a; select version()\""' '^8\.4'
    check "PostgreSQL 18" 'sg docker -c "docker exec ws-postgres psql -U postgres -tc \"create table t(i int)\" -c \"show server_version\""' '18\.'
    check "Redis" 'sg docker -c "docker exec ws-redis redis-cli set k v"' 'OK'
    check "trocar o PostgreSQL para o 17" 'ws db use postgres 17 && sg docker -c "docker exec ws-postgres psql -U postgres -tc \"show server_version\""' ' 17\.'
    check "voltar ao 18 com os dados" 'ws db use postgres 18 && sg docker -c "docker exec ws-postgres psql -U postgres -tc \"select count(*) from t\""' ' 0'
    check "porta só local" 'ss -ltn' '127\.0\.0\.1:5432'
    check "remover guarda os dados" 'ws db remove mysql --yes && ws db install mysql && sg docker -c "docker exec ws-mysql mysql -uroot -Ne \"show databases\""' $'\na\n'
    check "apagar dados exige digitar" '! ws db wipe ws-redis-8 --yes && sg docker -c "docker volume ls"' 'ws-redis-8'
    check "trocar a porta" 'ws db port redis 6390 && ss -ltn' '127\.0\.0\.1:6390'
    ws_tty() { printf 's\n%s\n' "$1" | script -qec "$ws db wipe ws-redis-8" /dev/null; }
    $ws db remove redis --yes >/dev/null
    ws_tty errado >/dev/null 2>&1
    check "palavra errada não apaga" 'sg docker -c "docker volume ls"' 'ws-redis-8'
    ws_tty apagar >/dev/null 2>&1
    check "palavra certa apaga" '! sg docker -c "docker volume ls" | grep ws-redis-8 && echo foi' 'foi'
    $ws db install redis >/dev/null
fi
if want sites; then
    mkdir -p ~/Dev/loja/public ~/Dev/painel
    cat >~/Dev/loja/public/index.php <<'PHP'
<?php echo PHP_VERSION, ' ', PHP_SAPI, ' https=', $_SERVER['HTTPS'] ?? '', ' ', $_SERVER['REQUEST_URI'], ' ', ini_get('memory_limit');
PHP
    echo 'APP_KEY=segredo' >~/Dev/loja/public/.env
    echo 'body{}' >~/Dev/loja/public/a.css
    echo '{"private":true,"scripts":{"dev":"vite"}}' | tee ~/Dev/loja/package.json >~/Dev/painel/package.json
    echo '<title>painel</title><script type="module" src="/a.js"></script>' >~/Dev/painel/index.html
    echo 'console.log(1)' >~/Dev/painel/a.js
    check "npm install" 'cd ~/Dev/painel && npm install --no-audit --no-fund -D vite >/dev/null 2>&1 && ls node_modules' 'vite'
    check "site em PHP" 'ws sites add ~/Dev/loja --php 8.3 --no-dev && curl -sS https://loja.test/rota/x' '8\.3\.[0-9]+ fpm-fcgi https=on /rota/x 512M'
    check "HTTP vai para HTTPS" 'curl -sSI http://loja.test/' '308.*'
    check "arquivo estático" 'curl -sS https://loja.test/a.css' 'body'
    check ".env não é entregue" 'curl -sS -o /dev/null -w "%{http_code}" https://loja.test/.env' '404$'
    check "adicionar de novo não muda nada" 'ws sites add ~/Dev/loja --php 8.3 --no-dev' 'Nada a fazer'
    check "PHP em uso não é removido" '! ws php remove 8.3 --yes' 'loja\.test'
    check "trocar o PHP do site" 'ws sites php loja 8.4 && curl -sS https://loja.test/' '8\.4\.[0-9]+ fpm'
    check "o PHP 8.3 do site foi desligado" '! systemctl --user is-active ws-php@8.3' 'inactive'
    check "site com npm run dev" 'ws sites add ~/Dev/painel && sleep 3 && curl -sS https://painel.test/' '<title>painel'
    check "o Vite entrega os módulos" 'curl -sS https://painel.test/@vite/client' 'WebSocket'
    check "desligar o npm run dev" 'ws sites dev painel off && ! systemctl --user is-active ws-dev-painel.test' 'inactive'
    check "ligar o npm run dev" 'ws sites dev painel on && sleep 3 && curl -sS https://painel.test/' '<title>painel'
    check "npm run dev que falha avisa" '! ws sites dev loja on' 'npm install'
    check "voltar atrás" 'ws sites dev loja off && curl -sS https://loja.test/' '8\.4'
    check "endereço de verdade é recusado" '! ws sites add ~/Dev/loja --name google.com' 'inválido'
    check "só nesta máquina" 'ss -ltnH "sport = :443"' '127\.0\.0\.1:443'
    check "o navegador aceita o certificado" 'certutil -L -d sql:$HOME/.pki/nssdb' 'ws-local'
    check "desligar o site" 'ws sites off loja && ! curl -sS https://loja.test/ && echo foi' 'foi'
    check "ligar o site" 'ws sites on loja && curl -sS https://loja.test/' '8\.4'
    check "ws sites config não muda nada" 'ws sites config' 'Nada a fazer'
    check "hosts" 'grep -c "\.test" /etc/hosts; head -n1 /etc/hosts' '^2'
    check "remover um site" 'ws sites remove painel --yes && ! grep painel /etc/hosts && ws sites' 'loja\.test'
    check "remover tudo" 'ws sites remove tudo --yes && ! grep -E "test|ws >>>" /etc/hosts && ! ls /usr/local/share/ca-certificates | grep ws- && echo foi' 'foi'
    check "instalar de novo traz os sites" 'ws sites install && curl -sS https://loja.test/' '8\.4'
fi
if $ws update --yes >/tmp/update.log 2>&1; then ok "ws update"; else bad "ws update: $(grep -B8 -E '✗' /tmp/update.log)"; fi
$ws status
bash -ic "$ws doctor"
if want php; then
    $ws php remove 8.5 --yes >/dev/null
    check "remover uma versão do PHP" 'ws php; ! test -e /usr/bin/php8.5 && php -v' 'PHP 8\.4'
fi
if want terminal; then
    before=$(cat ~/.bashrc)
    $ws terminal remove --yes >/dev/null
    if grep -q 'ws/init' ~/.bashrc; then bad "remover o terminal"; else ok "remover o terminal"; fi
    $ws restore "$($ws restore | head -n1 | cut -d' ' -f1)" --yes >/dev/null
    if [ "$before" = "$(cat ~/.bashrc)" ]; then ok "restaurar o backup"; else bad "restaurar o backup"; fi
fi
echo "falhas: $fails"
[ "$fails" -eq 0 ]
