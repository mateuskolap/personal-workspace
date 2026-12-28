# personal-workspace

Meu ambiente de trabalho em um só app de terminal, o `ws`. Ele prepara um computador novo e depois serve no dia a dia para trocar versões, atualizar programas e guardar configurações.

Feito para Ubuntu 24.04 ou mais novo.

## Computador novo

O login no GitHub vem antes, para o `ws` poder gravar as configurações:

```bash
sudo apt update && sudo apt install -y git gh
gh auth login
gh repo clone mateuskolap/personal-workspace ~/Dev/personal-workspace
cd ~/Dev/personal-workspace
./install.sh
```

O `install.sh` instala o Go, compila o app e abre a interface. Na tela **Início**, tecle `a` para marcar o que falta e `i` para instalar. Antes de começar, o `ws` mostra tudo o que vai fazer.

Depois da instalação, saia da sessão e entre de novo (o Docker precisa disso) e faça os logins: `ws git login` e `ws claude login`.

## Dia a dia

| Comando | O que faz |
|---|---|
| `ws` | abre a interface |
| `ws status` | mostra o que está instalado, desatualizado ou diferente |
| `ws php use 8.3` | troca a versão do PHP na hora, em todos os terminais |
| `ws php pin 8.3` | fixa a versão na pasta atual, com `.php-version` |
| `ws php ext xdebug -soap` | instala o xdebug e remove o soap na versão ativa |
| `ws sites add` | serve a pasta atual em `https://nome-da-pasta.test` e pergunta se roda o `npm run dev` junto |
| `ws sites dev loja` | liga ou desliga o `npm run dev` de um site |
| `ws sites php loja 8.3` | troca o PHP só desse site |
| `ws sites logs loja` | mostra os logs do site, do PHP e do `npm run dev` |
| `ws db use mysql 8.0` | troca a versão do banco; os dados de cada versão ficam separados |
| `ws db port redis 6380` | muda a porta |
| `ws ai` | prepara uma worktree e abre um agente de IA nela |
| `ws limux clean` | apaga as worktrees que você não usa mais |
| `ws update` | atualiza tudo o que está instalado |
| `ws sync` | compara as configurações e grava no Git o que eu aprovar |
| `ws doctor` | procura problemas |
| `ws restore` | lista os backups; com o nome de um deles, restaura |

`ws help` mostra tudo, e `ws help php` mostra as ações de um módulo. Com `--dry-run`, qualquer comando só mostra o que faria.

## Como funciona

- **Configurações** ficam em `config/`. O `ws` as copia para a máquina e, quando um lado muda, a tela **Sincronizar** mostra a diferença. Nada vai para o Git sem aprovação, e arquivos que pareçam ter senhas ou tokens são recusados.
- **Versões iniciais** ficam em `config/defaults.json`.
- **Particular:** VPN, aliases de SSH e tokens ficam em `~/.bashrc.local`, fora do Git.
- **Backups:** todo arquivo alterado é guardado antes em `~/.local/state/ws/backups`. Os registros ficam em `~/.local/state/ws/logs`.
- **PHP:** o comando `php` é um atalho do `ws` que escolhe a versão a cada execução: primeiro `WS_PHP`, depois o `.php-version` da pasta, depois a versão escolhida com `ws php use`.
- **Sites:** o Caddy atende em `https://nome.test` e entrega ao PHP-FPM da versão do site ou, em projetos só de Node, ao `npm run dev`. Tudo roda com o seu usuário, volta sozinho no próximo login e só aceita conexões desta máquina. A lista fica em `~/.config/ws/sites.json`, os endereços vão para um trecho próprio do `/etc/hosts`, e o certificado é criado na máquina e nunca sai dela. Um programa que já responde em uma porta também ganha endereço: `ws sites add . --port 8000 --no-dev`.
- **Tarefas com IA:** no Limux, o botão **+** (`Ctrl+Alt+Shift+N`) abre o assistente do `ws`, que também aparece sozinho quando o Limux abre sem nenhuma tarefa. Ele pergunta o projeto (os repositórios em `~/Dev`), a branch e o agente, e só lista os agentes instalados. A worktree fica em `~/Dev/worktrees/projeto/branch`, sai da branch principal já atualizada do GitHub e recebe uma cópia do `.env`, do `auth.json` e do `.claude/settings.local.json`. As dependências são instaladas em um painel ao lado. Atenção: com o mesmo `.env`, as worktrees usam o mesmo banco. Fora do Limux, `ws ai` abre o agente no próprio terminal.
- **Fonte:** o VS Code e o Ghostty usam a Operator Mono, que é paga e não vem no repositório. Instale a sua cópia em `~/.local/share/fonts`.
- **Python:** `ws python use` muda o comando `python`. O `python3` continua sendo o do Ubuntu, porque o sistema depende dele.
- **Bancos** só aceitam conexões desta máquina. MySQL: `root`, sem senha, com os logs binário, geral e de consultas lentas desligados. PostgreSQL: `postgres` / `postgres`. Redis: sem senha.

## Código

```
cmd/ws             início do programa
internal/core      execução, simulação, backup, apt, downloads e comparação
internal/agents    agentes de IA, worktrees e conversa com o Limux
internal/modules   um módulo para cada item do menu
internal/tui       interface
internal/cli       linha de comando
config             configurações e versões iniciais
test               teste do zero em contêiner e em máquina virtual
```

Um módulo novo é uma função que devolve um `*Module`, incluída em `modules.All()`, com a categoria do menu em `Group`. Para conferir as mudanças: `go vet ./... && go test -race ./...`.
