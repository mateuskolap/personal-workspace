# personal-workspace

Meu ambiente de trabalho em um só app de terminal, o `ws`. Ele prepara um computador novo e depois serve no dia a dia para trocar versões, atualizar programas e guardar configurações.

Feito para Ubuntu 24.04 ou mais novo.

## Computador novo

O repositório é privado, então o login no GitHub vem antes:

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
| `ws db use mysql 8.0` | troca a versão do banco; os dados de cada versão ficam separados |
| `ws db port redis 6380` | muda a porta |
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
- **Python:** `ws python use` muda o comando `python`. O `python3` continua sendo o do Ubuntu, porque o sistema depende dele.
- **Bancos** só aceitam conexões desta máquina. MySQL: `root`, sem senha. PostgreSQL: `postgres` / `postgres`. Redis: sem senha.

## Código

```
cmd/ws             início do programa
internal/core      execução, simulação, backup, apt, downloads e comparação
internal/modules   um módulo para cada item do menu
internal/tui       interface
internal/cli       linha de comando
config             configurações e versões iniciais
test               teste do zero em contêiner e em máquina virtual
```

Um módulo novo é uma função que devolve um `*Module`, incluída em `modules.All()`. Para conferir as mudanças: `go vet ./... && go test -race ./...`.
