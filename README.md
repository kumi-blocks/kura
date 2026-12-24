# Kura

Binário do Kura (蔵, armazém), o ledger da Kumi: o produto financeiro que guarda contas, saldos, lançamentos, holds, tarifas e titulares de cada tenant. É o produto que se vende, sobre a plataforma (Kagi, Kanri e Mado) e com as extensões Nagare e Kiroku, que vêm com qualquer produto (ADR 41). Um binário, vários deployments. `RUN_MODE=all` com os dois seletores completos serve para dev e BYOC pequeno.

| Deployment | `RUN_MODE` | Seletor | O que roda |
|---|---|---|---|
| `core-kura-ledger-api` | `api` | `KURA_API_SURFACES=write` | rotas `write` do contrato (todo método que não é GET) |
| `core-kura-query-api` | `api` | `KURA_API_SURFACES=query` | rotas `query` do contrato (todo GET), lidas do `<base>_read` |
| `core-kura-outbox-worker` | `worker` | `KURA_WORKERS=relay` | relay da outbox de cada tenant para o Redpanda |
| `core-kura-projector-worker` | `worker` | `KURA_WORKERS=projector` | projetor: consome os tópicos e grava o `<base>_read` |
| `core-kura-holds-worker` | `worker` | `KURA_WORKERS=holds` | cancela os holds vencidos e devolve o saldo ([Expiração de holds](#expiração-de-holds)) |
| `core-kura-scheduler-worker` | `worker` | `KURA_WORKERS=scheduler` | lança as transações agendadas na data ([Lançamentos agendados](#lançamentos-agendados)) |
| `core-kura-closing-worker` | `worker` | `KURA_WORKERS=closing` | fecha cada dia de cada ledger e publica o relatório ([Fechamento diário](#fechamento-diário)) |
| `core-kura-partitions-worker` | `worker` | `KURA_WORKERS=partitions` | cria as partições mensais à frente do relógio ([Partições mensais](#partições-mensais)) |

Os padrões são `write` e `relay`. No contrato, todo GET é `x-kumi-surface: query` e todo outro método é `write`; o `make api-lint` (alvo `api-surfaces`) e a leitura do contrato no boot recusam um contrato fora dessa regra. É ela que deixa o Envoy rotear só pelo método: GET em `/kura/` vai para a query-api, o resto para a ledger-api (KUM-67).

Comandos em [Rodar](#rodar) e [Testar](#testar).

## Objetivo

- Registrar cada movimento de dinheiro em partidas dobradas, com cabeçalho imutável: estornar grava uma transação nova.
- Dar saldo e histórico consistentes por tenant, com escrita e leitura em superfícies separadas (`write` e `query`).
- Publicar cada mudança como evento (outbox e Redpanda) para o Nagare entregar ao cliente e o Kiroku registrar na trilha.
- Não autentica pessoas nem cria tenants: o token vem do Kagi e os tenants vêm do registro do Kanri.

## Contrato (`api/openapi/kura.v1.yaml`)

O contrato sai do código (ADR 10, piloto no ADR 12): as operações são registradas com o huma em `internal/*/httpapi/operations.go`, os corpos ficam em `internal/apitypes` e os códigos `KURA-*` em `internal/errcodes`. `core-kura openapi` imprime o documento que o processo serve; `api/openapi/kura.v1.yaml` é o snapshot commitado, e o teste `TestCommittedSpecIsWhatTheCodeServes` falha quando os dois divergem (`make openapi` regrava). A política de escopo de cada rota, a página de docs e o CI de contrato (`openapi.yml`) leem esse documento.

| Comando | O que faz |
|---|---|
| `make openapi` | regrava o snapshot e a matriz de acesso a partir do código |
| `make api-lint` | `vacuum` no snapshot e a superfície de cada operação (também roda no `make lint`) |
| `make api-breaking` | compara o snapshot com a última tag `v*` |

Erro novo: `errs.Define` em `internal/errcodes` com o próximo `KURA-NNNN`, e a operação o declara em `Errors`. Número lançado nunca muda. A página de docs fica em `/kura/v1/docs` (`API_DOCS_MODE`: `protected`, o padrão, pede token; `public`; `off`).

## Autenticação e escopos

Toda rota `/kura/v1/*` exige `Authorization: Bearer <JWT>` (nas rotas de dinheiro, `Authorization: DPoP <JWT>` com o header `DPoP`, esquema `dpopAuth` do contrato), validado localmente com o `kumi-auth` contra o JWKS configurado, em qualquer ambiente (não há mais leitura sem assinatura). Só access tokens `ES256` com `typ: at+jwt`; `iss`, `aud`, `exp` e `iat` (obrigatórios) e `nbf` são conferidos com folga de `AUTH_LEEWAY`. O IdP do cliente entra por federação no nosso IdP: o Kura aceita um formato de token só. O tenant vem só do claim `tid`.

| Situação | Resposta |
|---|---|
| sem token, token forjado, sem assinatura (`alg: none`), outro algoritmo, expirado, `aud`/`iss` errados, sem `tid` | 401 `KUMI-0002` |
| `tid` de tenant não configurado | 401 `KUMI-0013` |
| falta o escopo da rota (ou a rota não tem escopo definido: nega por padrão) | 403 `KUMI-0004` |
| JWKS nunca obtido (emissor fora do ar) | 503 `KUMI-0015` |
| token emitido antes de uma revogação do tenant, do `sub` ou do `client_id` (`kagi.access.revoked.v1`) | 401 `KUMI-0002` |
| escopo de dinheiro (`kura:transactions:write`, `kura:transactions:reverse`, `kura:holds:write`) com token que não é DPoP, ou de pessoa sem MFA (ADR 16) | 401 `KUMI-0002`, `WWW-Authenticate: DPoP error="invalid_token"`, `"invalid_dpop_proof"` ou `"insufficient_user_authentication"` |
| escopo `step_up` (`kura:limits:write`, `kura:fees:write`) com token de pessoa sem MFA, salvo se o tenant o deixou opcional; token de app passa (ADR 40) | 401 `KUMI-0002`, `WWW-Authenticate` com `insufficient_user_authentication` e `max_age=600` |
| tenant acima da cota (a taxa do contrato ou, sem ela, `RATELIMIT_DEFAULT_*`; chave `tid:kura`) | 429 `KUMI-0012` |

Escopos (claim `scope`, separados por espaço), declarados por operação e lidos do contrato gerado:

| Escopo | Rotas |
|---|---|
| `kura:ledgers:read` | `GET /kura/v1/ledgers`, `GET /kura/v1/ledgers/{ledger_id}` |
| `kura:ledgers:write` | `POST /kura/v1/ledgers` |
| `kura:assets:read` | `GET /kura/v1/assets`, `GET /kura/v1/assets/{asset}` |
| `kura:assets:write` | `POST /kura/v1/assets` |
| `kura:accounts:read` | `GET /kura/v1/accounts`, `GET /kura/v1/accounts/{account_id}` |
| `kura:accounts:write` | `POST /kura/v1/accounts`, `PATCH /kura/v1/accounts/{account_id}` |
| `kura:balances:read` | `GET /kura/v1/accounts/{account_id}/balances`, `GET /kura/v1/accounts/{account_id}/balances/{asset}` |
| `kura:limits:write` | `PUT /kura/v1/accounts/{account_id}/balances/{asset}` (limite de cheque especial) |
| `kura:statements:read` | `GET /kura/v1/accounts/{account_id}/statement`, `GET /kura/v1/ledgers/{ledger_id}/closes`, `GET /kura/v1/ledgers/{ledger_id}/closes/{day}`, `GET /kura/v1/ledgers/{ledger_id}/closes/{day}/balances` |
| `kura:transactions:read` | `GET /kura/v1/transactions`, `GET /kura/v1/transactions/{transaction_id}`, `GET /kura/v1/scheduled-transactions`, `GET /kura/v1/scheduled-transactions/{scheduled_transaction_id}` |
| `kura:transactions:write` | `POST /kura/v1/transactions`, `POST /kura/v1/scheduled-transactions`, `POST /kura/v1/scheduled-transactions/{scheduled_transaction_id}/cancel` |
| `kura:transactions:reverse` | `POST /kura/v1/transactions/{transaction_id}/reversal` (estornar fica separado de lançar, ADR 32) |
| `kura:holds:read` | `GET /kura/v1/holds`, `GET /kura/v1/holds/{hold_id}` |
| `kura:holds:write` | `POST /kura/v1/holds`, `POST /kura/v1/holds/{hold_id}/commit`, `POST /kura/v1/holds/{hold_id}/cancel` |
| `kura:routes:read` | `GET /kura/v1/ledgers/{ledger_id}/routes`, `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}`, `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/versions/{route_version}` |
| `kura:routes:write` | `POST /kura/v1/ledgers/{ledger_id}/routes`, `PUT /kura/v1/ledgers/{ledger_id}/routes/{route_code}`, `DELETE /kura/v1/ledgers/{ledger_id}/routes/{route_code}` |
| `kura:fees:read` | `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees`, `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees/versions/{fee_version}`, `POST /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees/simulation` |
| `kura:fees:write` | `PUT` e `DELETE /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees` |
| `kura:license:read` | `GET /kura/v1/license` ([Licença](#licença)) |

Escrita não implica leitura: peça os dois quando precisar. Rota sem escopo no contrato responde 403; `TestRoutePolicyComesFromTheGeneratedSpec` fixa as rotas e os escopos.

Quem pode chamar cada rota está no escopo dela (ADR 42): uma pessoa ou um app do tenant do token, e só sobre ele. A `kumi-auth` recusa os outros com 403 `KUMI-0004` e um token sem `kumi_caller` com 401 `KUMI-0002`. A matriz completa está em `api/openapi/kura.v1.access.csv`.

O bloco `x-kumi-scopes` na raiz do contrato (ADR 32) declara cada escopo com descrição, rótulo da página do console (`en` e `pt`), quem pode chamar (`callers`), sobre qual tenant (`tenant`, ADR 42) e marcas (`money`, `step_up`), e é a fonte do catálogo do Kagi. Ele sai de `internal/platform/httpkit/scopes.go`; O processo não sobe com escopo usado sem declaração, escopo declarado sem rota ou declaração que fere as regras do ADR 42; `TestEveryRouteRefusesWhoItsScopeDoesNotTake` manda a toda rota um token de cada tipo de chamador, e `TestOnlyKumiAuthTellsCallersApart` reprova código que decide sozinho quem chama. A marca `money` também põe a rota no esquema `dpopAuth` e na política de dinheiro da `kumi-auth`. A marca `step_up` é imposta pela API, não só pelo console (ADR 40): `TestEveryRouteRefusesWhoItsScopeDoesNotTake` reprova rota marcada que deixe passar pessoa sem MFA.

A ordem em cada rota é a do ADR 02: token, escopo, tenant e rate limit (`RATELIMIT_BACKEND` `memory` ou `valkey`, com falha aberta; a taxa é a do contrato do tenant; sem ela vale `RATELIMIT_DEFAULT_RPS`, e sem as duas nada é limitado).

Trilha de auditoria (ADR 23): todo evento do outbox leva o ator em `ce_actorid`/`ce_actortype` (`user` ou `app` pelo token; `system` com o nome do job nos workers, `kura-hold-expiry`, `kura-scheduler`, `kura-daily-close`). As leituras de titular, saldo e extrato são `x-kumi-audit: sensitive` no contrato, e `TestEveryReadOfHolderDataIsSensitive` reprova leitura com dado de titular sem a marca. `AUDIT_ACCESS_READS` (`off`, o padrão, não registra nada; `sensitive`; `all`; `kiroku`, que lê a política de cada tenant de `kiroku.settings.v1` em `KAFKA_BROKERS` e segura o `/readyz` até lê-la) liga o registro de acesso do middleware. Um tenant com a extensão Kiroku desligada não gera registro, nem de negação; na dúvida (tenant desconhecido, registro velho ou sem o bloco `extensions`), registra (ADR 41). O outbox publica sempre, com ou sem extensão ligada, porque o projetor do Kura lê os mesmos tópicos.

### Licença

O processo não sobe sem licença válida para o produto `kura` (`kumi-license`), em todo modo de execução. Licença vencida sobe; aí só a criação de ledger é recusada (`403 KUMI-0017`) e o `migrate up` também recusa. O caminho do dinheiro (lançamentos, holds, estornos, agendamentos), as leituras e o resto do catálogo seguem (ADR 04). O arquivo é relido a cada `LICENSE_CHECK_EVERY` e a métrica é `kumi.license.days_remaining`.

A licença e o `tenants.json` são um par (ADR 39). Com `TENANCY_FEED=file`, a licença precisa ter `registry_sha256`, o SHA-256 dos bytes exatos do arquivo; com `kafka`, não pode ter. Um espaço a mais no arquivo já desfaz o par:

| Momento | Par que não bate |
|---|---|
| Início | o processo não sobe |
| Releitura (`TENANCY_FEED_RELOAD_EVERY`) | relê a licença e compara de novo; se ainda não bate, segue com o último registro bom, registra erro e tenta na leitura seguinte. A métrica `kumi.license.registry_mismatch` fica em 1 |

Troque os dois arquivos juntos, no mesmo Secret. O `migrate up` só confere a licença, não o par. `GET /kura/v1/license` (escopo `kura:license:read`) mostra id, produtos, prazo, estado e `registry_matches` da licença instalada, nunca o token; com `TENANCY_FEED=kafka`, o nosso SaaS, responde 404 `KUMI-0005`.

As chaves confiáveis vêm do binário (`trusted_keys.json` do `kumi-license`). Só um binário compilado com `-tags kumi_dev` (`make build-dev`, `make run`) confia também nas chaves de `LICENSE_DEV_TRUSTED_KEYS_FILE`. Para rodar local, `make dev-license` emite em `KUMI_LICENSE_DIR` o `license.jwt` com o hash do `config/tenants.json` e o `trusted_keys.json` de uma chave descartável, que nunca vai para o disco. Ele usa a CLI `kumi-license` do checkout de `tools` ao lado deste (`LICENSE_TOOL_DIR`, padrão `../tools/kumi-license`). A pasta é só do Kura: outro repositório tem outro `tenants.json`, logo outra licença. Rode de novo quando o `config/tenants.json` mudar, e nunca commite a pasta.

Com `make run`, o perfil `local` confia no JWKS do `dev-issuer` em `${KUMI_DEV_HOST}:8085` (`config/local.env`). O `dev-issuer` fica no repositório `tools` e emite tokens com `dev-issuer mint --tid <tenant> --scope "<escopos>"`.

## Rodar

O perfil vem de `KUMI_ENV` (`kumi-runtime`): `config/<perfil>.env` preenche o que o ambiente ainda não define, e variável de ambiente sempre vence.

| Perfil | Onde roda | Arquivo |
|---|---|---|
| `local` | na sua máquina, com a infra do ambiente de dev (nenhum container local) | [`config/local.env`](config/local.env) |
| `dev` | no cluster k3s de dev; o chart define `KUMI_ENV=dev` e sobrescreve o que precisar | [`config/dev.env`](config/dev.env) |
| (vazio) | testes: só variáveis de ambiente | - |

```bash
export KUMI_DEV_HOST=<host do ambiente de dev>
export KUMI_LICENSE_DIR=<pasta fora do repositório, só para a licença de dev do Kura>
```

```bash
make dev-license   # uma vez, e de novo quando o config/tenants.json mudar
make run
```

`make run` roda com `KUMI_ENV=local`: cria (se faltar) e migra o banco `kura_<usuário>` no Postgres de dev e sobe API (`write,query` em `:8120`, admin em `:8122`) e workers `relay`, `projector` e `partitions`. Não precisa de Docker.

- **Isolamento:** `KUMI_DEV_USER` (padrão: o usuário do sistema, em minúsculas e só `[a-z0-9_]`) dá o banco `kura_<usuário>` e o sufixo `-<usuário>` nos consumer groups (`KAFKA_GROUP_SUFFIX`). O processo local nunca migra o banco do Kura implantado nem tira mensagens dos grupos dele.
- **Tópicos são compartilhados:** os nomes dos tópicos fazem parte do contrato e vão gravados no outbox, então o local publica e consome nos mesmos `kura.*.v1` do dev. Os eventos de quem roda local chegam aos consumidores do dev (e vice-versa, no seu banco local); no ambiente de dev isso é aceitável e os consumidores deduplicam por id de evento.
- **Portas** usadas em `${KUMI_DEV_HOST}`: Postgres `5432`, Redpanda (listener externo) `19092`, OTel Collector `4318`, `dev-issuer` `8085`.
- **Tenants:** `TENANCY_FEED=file` com o `config/tenants.json` do repositório (os dois tenants de dev, `…000a` e `…000b`, ativos, com o `kura` e as duas extensões sempre ligadas). O arquivo tem os bytes que o `registry.EncodeFile` da `kumi-tenancy` escreve, e o teste `TestRepositoryTenantsFileHasTheBytesTheLicenseHashes` reprova outro formato. O caminho é relativo, como o do perfil: rode da raiz do Kura, como o `make run` faz.
- `make migrate` e `make migrate-status` também usam `KUMI_ENV=local` por padrão; `KUMI_ENV= make migrate` volta a usar só o ambiente.

## Configuração

| Variável | Uso |
|---|---|
| `AUTH_JWKS_URL` | JWKS só com as chaves do access token: `/.well-known/access-token-jwks` do Kagi (ADR `06`); obrigatória nas superfícies de API |
| `AUTH_ISSUER` | valor exato do claim `iss` |
| `AUTH_AUDIENCE` | valor que o claim `aud` precisa conter (`kura`) |
| `AUTH_LEEWAY` | folga de relógio para `exp`/`nbf`, padrão `30s`, máximo `5m` |
| `AUTH_DPOP_ORIGINS` | origens públicas que o `htu` da prova DPoP pode ter, separadas por vírgula (a borda no SaaS, o gateway do cliente no BYOC). Vazia, vale o `Host` da requisição, o que só serve quando o cliente chama o Kura direto |
| `AUTH_DPOP_WINDOW` | idade máxima da prova DPoP, padrão `60s`, máximo `5m` |
| `AUTH_JWKS_REFRESH_EVERY` / `AUTH_JWKS_MIN_REFRESH_WAIT` | cache do JWKS (padrão `10m`) e intervalo mínimo entre buscas por `kid` desconhecido (padrão `30s`) |
| `AUTH_REVOCATION_BROKERS` | brokers do tópico de revogação; vazia = `KAFKA_BROKERS`. Sem nenhum dos dois, a API não sobe |
| `AUTH_REVOCATION_TOPIC` / `AUTH_REVOCATION_LOOKBACK` | tópico (`kagi.access.v1`) e janela relida na partida (`20m`). O tópico precisa existir: o `/readyz` só responde 200 depois de lê-lo até o fim da janela |
| `DATABASE_URL` | role da aplicação, sem superuser, sem `BYPASSRLS` e sem ser (nem herdar) o dono das tabelas |
| `KURA_JOBS_DATABASE_URL` | workers `holds`, `scheduler` e `closing`: role próprio dos jobs que passam por todos os tenants, obrigatório para eles e diferente do `DATABASE_URL`. Também sem `BYPASSRLS`: cada transação abre no tenant da vez |
| `READ_DATABASE_URL` | lado de leitura (query-api, projetor, `reproject`); vazia = `DATABASE_URL` |
| `KAFKA_BROKERS` | obrigatória na API (tópicos do Kagi) e nos workers `relay` e `projector`, separada por vírgula |
| `KURA_API_SURFACES` | `write` (padrão), `query` ou `write,query` |
| `KURA_WORKERS` | `relay` (padrão), `projector`, `partitions`, `holds`, `scheduler`, `closing` ou uma lista deles |
| `KAFKA_GROUP_SUFFIX` | sufixo do consumer group do `projector`; só no perfil `local` |
| `DATABASE_SCHEMA` | base dos schemas do produto, padrão `kura` ([Banco](#banco)) |
| `TENANCY_*` | obrigatória, ver [Registro de tenants](#registro-de-tenants-do-kanri-kum-119-adr-13-e-21) |

O worker roda um relay de outbox por tenant (`kumi-events`). Os tópicos precisam existir: o Kura não cria tópico. A imagem não tem shell: o healthcheck é `/core-kura healthcheck`, que consulta o `/readyz`.

## Testar

| Comando | O que roda |
|---|---|
| `make test` | testes de unidade com `-race` e cobertura, sem Docker |
| `make test-integration` | `tests/integration` com Testcontainers (Postgres e Redpanda). Precisa do Docker |
| `make test-invariants` | `tests/invariants`: as invariantes do ledger sob concorrência e em sequências aleatórias. Precisa do Docker |
| `make test-load` | `tests/load`: a carga do lançamento, em cerca de 17 min ([Carga](#carga)). Precisa do Docker e de uma máquina sem outro trabalho |
| `make lint` | `gofmt`, `go vet`, `golangci-lint`, Squawk nas migrações (`migrate-lint`) e o lint do contrato (`api-lint`) |
| `make openapi` | regrava `api/openapi/kura.v1.yaml` e a matriz `api/openapi/kura.v1.access.csv` a partir do código |

Os alvos com Docker leem `DOCKER_HOST` do contexto atual do `docker`. O `api-lint` vem do `mk/api.mk` do `kumi-apitools` (repositório `tools`): o Makefile usa `../../tools/kumi-apitools` quando existe, senão clona a versão fixada em `~/.cache/kumi`.

No GitHub, o `ci.yml` roda `make build lint test` em todo PR e merge na `develop`. O `integration.yml` roda `make test-integration test-invariants` só por `workflow_dispatch`. O `openapi.yml` confere o contrato nos PRs para a `develop` e, no push na `develop`, abre ou atualiza o PR do contrato no `kumi-api-docs`.

Antes de todo push na `develop` que mude mais que Markdown, rode `make pre-push` com o Docker de pé, já com o `git pull --rebase` feito. Se a `develop` andar durante a rodada, faça o rebase e repita só quando os commits novos mexerem no código que a sua mudança usa ou altera. Ele roda o mesmo que o CI e mais as suítes que precisam de Docker (`make test-integration test-invariants`). Essas o CI não roda, para poupar os minutos do Actions: o `integration.yml` só sobe à mão (`workflow_dispatch`). O `pre-push` também falha quando o código alcança uma vulnerabilidade publicada (`make vuln`, com o govulncheck) ou quando um commit novo traz um segredo (`make secrets`, com o gitleaks).

O `make contract-gate`, que o `pre-push` roda, compara o contrato com o da `develop` remota e recusa a quebra sem motivo. O motivo vai no fim da mensagem do commit que quebra: `Api-Breaking: <motivo>`.

### Carga

`make test-load` mede `POST /v1/transactions` do middleware de autenticação até o commit, num Postgres com `fsync` ligado. Roda só na máquina de quem mede, nunca no GitHub Actions. `LOAD_NETWORK=0s` ou `1ms` escolhe a ida e volta de rede até o banco. Para os perfis: `LOAD_FLAGS="-cpuprofile cpu.out -memprofile mem.out"`.

- **Cenários:** contas distintas, todos os lançamentos debitando a mesma conta, e um tenant vizinho que disputa uma conta (metade da carga) no mesmo pool.
- **Carga:** um teto com 32 chamadores em laço, e taxas fixas com intervalos aleatórios e semente fixa, em que a latência conta desde a hora em que o pedido deveria sair.
- **Dados:** 10.000 contas por tenant com saldo já criado, duas pernas por lançamento, 5 rodadas de 10 s por carga, com os cenários alternados.
- **Fora da medição:** o socket HTTP, o rate limit, o relay, a projeção, rotas com tarifas e um histórico grande. O gerador divide a CPU com o Postgres.

**Linha de base de 2026-12-24** (container de nuvem compartilhado, Intel Xeon com 4 CPUs e 15 GB, Go 1.27.5, Postgres 18.7, pool de 10, `fsync` de 0,17 ms em média). Mediana das 5 rodadas, e no p99 também o mínimo e o máximo. Nenhum erro em 193 mil lançamentos medidos. Com 1 ms de rede:

| Cenário | Carga | Lançamentos/s | p50 (ms) | p95 (ms) | p99 (ms) |
|---|---|---|---|---|---|
| contas distintas | teto | 318 | 99,6 | 108,9 | 113,7 [112,2 a 115,0] |
| contas distintas | 100/s | 102 | 26,9 | 30,1 | 31,6 [30,3 a 33,1] |
| contas distintas | 200/s | 201 | 30,0 | 35,9 | 42,2 [40,4 a 44,9] |
| mesma conta | teto | 86 | 372,4 | 385,8 | 418,4 [408,0 a 448,6] |
| mesma conta | 25/s | 26 | 24,9 | 36,6 | 43,4 [40,8 a 50,3] |
| mesma conta | 50/s | 51 | 27,5 | 53,0 | 69,8 [56,8 a 78,6] |
| vizinho disputa uma conta, nas contas distintas | 100/s | 102 | 26,7 | 29,4 | 31,1 [30,1 a 31,5] |
| vizinho disputa uma conta, nas contas distintas | 200/s | 158 | 1.395,0 | 2.612,1 | 2.712,3 [2.023,2 a 2.750,9] |

Sem rede (banco em loopback):

| Cenário | Carga | Lançamentos/s | p50 (ms) | p95 (ms) | p99 (ms) |
|---|---|---|---|---|---|
| contas distintas | teto | 892 | 35,4 | 41,2 | 44,4 [43,6 a 51,2] |
| contas distintas | 200/s | 202 | 4,6 | 6,2 | 8,1 [7,6 a 9,0] |
| mesma conta | teto | 418 | 59,7 | 178,0 | 373,7 [351,6 a 407,2] |
| mesma conta | 50/s | 51 | 4,7 | 6,6 | 7,8 [7,7 a 10,2] |
| vizinho disputa uma conta, nas contas distintas | 200/s | 202 | 4,7 | 6,1 | 8,3 [6,8 a 8,7] |

Compare só execuções da mesma máquina: o disco daqui confirma um `fsync` muito mais rápido que um disco de nuvem comum.

## Tópicos

| Tópico | Eventos |
|---|---|
| `kura.ledger.v1`, `kura.asset.v1`, `kura.account.v1`, `kura.balance_key.v1` | catálogo |
| `kura.transaction.v1` | lançamentos: `kura.transaction.created.v1`, `kura.transaction.reversed.v1` |
| `kura.hold.v1` | holds: `kura.hold.created.v1`, `kura.hold.committed.v1`, `kura.hold.canceled.v1` (cancel pedido), `kura.hold.expired.v1` (cancelado no prazo; `status = canceled`, `cancel_reason = expired`) |
| `kura.scheduled_transaction.v1` | transações agendadas: `kura.scheduled_transaction.created.v1`, `kura.scheduled_transaction.posted.v1`, `kura.scheduled_transaction.failed.v1`, `kura.scheduled_transaction.canceled.v1` |
| `kura.fee_package.v1` | pacotes de tarifa: `kura.fee_package.created.v1`, `kura.fee_package.updated.v1`, `kura.fee_package.deactivated.v1` |
| `kura.route.v1` | rotas: `kura.route.created.v1`, `kura.route.updated.v1`, `kura.route.deactivated.v1` |
| `kura.holder.v1` | titulares: `kura.holder.created.v1`, `kura.holder.updated.v1` |
| `kura.daily_close.v1` | fechamento diário: `kura.daily_close.balances.v1` (partes de até 500 saldos) e depois `kura.daily_close.completed.v1` ([Fechamento diário](#fechamento-diário)) |

No ambiente de dev, o provisionamento do `kumi-gitops` (`environments/dev/kumi-provision.yaml`) cria esses tópicos com 3 partições, `cleanup.policy=delete` e retenção de 7 dias. O projetor consome todos os tópicos acima no grupo `core-kura-projector`. O consumer do `kumi-events` reenvia para `core-kura-projector.retry` o evento que falhou e manda para `core-kura-projector.dlq` o que não consegue aplicar (ADR 15); com o banco fora do ar ele espera, sem gastar tentativa; esses dois tópicos são do grupo, não de cada tópico de origem.

**Os tópicos são criados fora do Kura**, com partições, réplicas e retenção por ambiente.

## Idempotência

Toda escrita recebe `Idempotency-Key`: obrigatória nas que movem dinheiro (`KUMI-0007` sem ela), opcional nas outras (ledger, asset, conta, limite, rota, tarifas, titular, cancelamento de agendamento). Só a simulação de tarifas não recebe, porque não grava nada. A regra é a mesma em todas, em `internal/idempotency`: a resposta é guardada em `idempotency_keys` na mesma transação da escrita.

- Mesma chave e mesmo corpo: a primeira resposta, com `Idempotent-Replayed: true`, também quando ela foi uma recusa (4xx). Outro corpo: 422 `KUMI-0008`. Ainda em andamento: 409 `KUMI-0009`.
- `KUMI-0006`, `KUMI-0009` e 5xx não são guardados: a mesma chave pode ser mandada de novo.
- De titular, só o id fica guardado; a repetição devolve o titular como está agora. Nome e documento ficam só na tabela `holders`.
- A chave vale 7 dias. O worker `KURA_WORKERS=holds` apaga as vencidas de cada tenant a cada 10 minutos.

Os 409 que não são do estado do recurso têm cada um o seu código:

| Código | Quando | Repetir? |
|---|---|---|
| `KUMI-0006` | a escrita perdeu para outras ao mesmo tempo; nada foi gravado | sim, o mesmo pedido |
| `KUMI-0009` | um pedido com a mesma chave está em andamento | sim, o mesmo pedido |
| `KURA-0025` | valor único já usado (nome do ledger, código do asset ou da rota, `alias`, documento, `external_id`) | não |
| `KURA-0026` | a leitura ainda não chegou ao `min_version` | sim, depois do `Retry-After` |

## Holds

`POST /kura/v1/holds` move o valor de `available` para `on_hold` sem mexer em `posted`. `POST /kura/v1/holds/{hold_id}/commit` lança as pernas (o mesmo núcleo do `POST /kura/v1/transactions`, com `type = hold_commit`) e libera o hold inteiro: o que não foi capturado volta para `available`, e o hold fica `committed`, mesmo num commit parcial. `POST /kura/v1/holds/{hold_id}/cancel` devolve o valor sem lançamento. Os três exigem `Idempotency-Key`. `GET /kura/v1/holds` e `GET /kura/v1/holds/{hold_id}` são da superfície query.

- Lock em ordem fixa: hold (`FOR UPDATE`), contas (`FOR SHARE`, por id), saldos (`FOR UPDATE`, por conta, asset e chave). Um lançamento comum não trava hold, então não há ciclo com ele.
- Criar e cancelar gravam uma transação interna (`hold`, `hold_cancel`) e uma operation sem entry, com `on_hold_before/after` e a versão do saldo. O commit soma a liberação na operation da primeira perna sobre o saldo reservado.
- Hold cancelado tem `cancel_reason`: `requested` (pelo `POST .../cancel`) ou `expired` (no prazo). A coluna `holds.cancel_reason` guarda o motivo na verdade (migrações `ledger/00004` e `00005`); holds cancelados antes dela ficam sem motivo.
- Hold com `expires_at` vencido e ainda `pending`: commit ou cancel o cancelam na hora com `cancel_reason = expired`, publicam `kura.hold.expired.v1` e respondem `KURA-0003`. Sem chamada, o worker `holds` faz o mesmo ([Expiração de holds](#expiração-de-holds)).
- O commit publica também `kura.transaction.created.v1` da transação `hold_commit`.
- Commit por rota: `route_code` + `amount` (+ `route_version`, `accounts`) no lugar de `legs`, resolvido na mesma transação depois do lock do hold. As pernas da rota que levam o `amount` no sentido que diminui o saldo reservado (mesmo asset e balance_key) consomem o hold: o `account_param` delas que faltar em `accounts` recebe a conta do hold. Sem nenhuma dessas pernas na conta do hold, ou rota em outro asset, é `KURA-0022`. Taxa que debita a conta do hold sai do valor reservado (e conta para o limite `KURA-0012`); taxa em outra conta sai dela.

## Expiração de holds

O worker `KURA_WORKERS=holds` roda um loop por tenant do registro, em qualquer status (tenant novo entra sem reiniciar, a cada `KURA_TENANT_SCAN_INTERVAL`; `byoc` e `platform` ficam de fora). A cada `KURA_HOLD_EXPIRY_INTERVAL`, o loop pega um hold `pending` com `expires_at <= agora` por vez, com `FOR UPDATE SKIP LOCKED`, e o cancela pelo mesmo caminho do `POST /kura/v1/holds/{hold_id}/cancel`, numa transação própria, até não sobrar nenhum ou chegar a `KURA_HOLD_EXPIRY_BATCH`.

- Commit ou cancel em andamento travam o hold antes; o worker pula esse hold e quem chegou primeiro liquida. O saldo só muda na transação que viu o hold `pending` com a linha travada, então volta uma vez só.
- Tudo está no banco: se o processo morre no meio, a transação volta atrás e a próxima volta (deste ou de outro processo) pega o hold. Duas réplicas não colidem.
- Um hold que falha (erro no log com `hold_id`) é pulado na rodada e tentado de novo na próxima; os outros seguem.

| Variável | Uso |
|---|---|
| `KURA_HOLD_EXPIRY_INTERVAL` | intervalo entre rodadas de cada tenant, padrão `5s` |
| `KURA_HOLD_EXPIRY_BATCH` | máximo de holds por tenant por rodada, padrão 500 |

Métricas (OTLP), por `tenant_id`: `kura_holds_expired_total`, `kura_hold_expiry_overdue_seconds` (há quanto tempo venceu o hold mais antigo ainda `pending`; 0 sem nenhum) e `kura_hold_expiry_last_success_timestamp_seconds`. Alertas sugeridos (as regras ainda não estão versionadas):

- `KuraHoldExpiryOverdue` (atraso acima de 60s por 5m): veja no log do `core-kura-holds-worker` o `expire hold failed` com o `hold_id`. Erro de conta ou saldo do hold é bug: abra card com o `hold_id`. Banco fora do ar some sozinho quando ele volta.
- `KuraHoldExpiryStale` (nenhuma rodada sem erro em 10 minutos, ou métrica ausente): o worker parou, não sobe ou não alcança o banco. Confira o pod e o `DATABASE_URL`.

## Lançamentos agendados

`POST /kura/v1/scheduled-transactions` (exige `Idempotency-Key`) guarda um lançamento para `execute_at`: o mesmo corpo do `POST /kura/v1/transactions` (pernas, ou `route_code` + `amount` + `accounts`) mais `execute_at`, que precisa estar no futuro e no máximo 366 dias à frente (`KUMI-0001` no campo `execute_at`). Na criação o Kura valida o lançamento como se fosse lançar agora (contas, ledger, rota, tarifas, balanceamento) e recusa com o mesmo erro, sem mexer em saldo; saldo suficiente só é visto na execução. O agendamento guarda o pedido como veio: rota sem `route_version` usa a versão ativa na hora de lançar. `external_id` é único por tenant entre os agendamentos (`KURA-0025`) e passa para a transação lançada.

- Estados: `scheduled` → `posted` | `failed` | `canceled`. A `version` começa em 1 e sobe a cada mudança.
- `POST /kura/v1/scheduled-transactions/{scheduled_transaction_id}/cancel` só cancela `scheduled`; nos outros estados responde 409 `KURA-0024`. `Idempotency-Key` é opcional: com a mesma chave, a repetição devolve a primeira resposta (`Idempotent-Replayed: true`); sem chave, o segundo cancel recebe o 409.
- `GET /kura/v1/scheduled-transactions` (filtros `ledger_id`, `status`, `external_id`; mais novo primeiro, com cursor) e `GET /kura/v1/scheduled-transactions/{scheduled_transaction_id}` (com `min_version`) são da superfície query.
- A transação lançada traz `scheduled_transaction_id` e é publicada como qualquer lançamento (`kura.transaction.created.v1`).

O worker `KURA_WORKERS=scheduler` segue o desenho da [Expiração de holds](#expiração-de-holds): um loop por tenant que, a cada `KURA_SCHEDULER_INTERVAL`, pega um agendamento `scheduled` com `execute_at <= agora` por vez, com `FOR UPDATE SKIP LOCKED`, e o lança pelo mesmo núcleo do `POST /kura/v1/transactions`, numa transação própria, até não sobrar nenhum ou chegar a `KURA_SCHEDULER_BATCH`.

- Cancel em andamento trava o agendamento antes; o worker pula e quem chegou primeiro decide. Duas réplicas não lançam o mesmo agendamento duas vezes.
- Erro de negócio no lançamento (saldo insuficiente, conta bloqueada, rota desativada, `external_id` já usado...) marca o agendamento `failed` com `failure.code` e `failure.detail`, sem mexer em saldo. Não há nova tentativa: agende de novo.
- Erro de infraestrutura (banco fora do ar) deixa o agendamento `scheduled`; ele é pulado na rodada e tentado na próxima.

O agendador só lança para o tenant que o `Gate` admitiria numa requisição naquele momento (ADR 21). A consulta é ao registro em memória, uma por agendamento, já com a linha travada e logo antes de lançar:

| Registro | Agendamento que vence |
|---|---|
| `active`, com o `kura` contratado | é lançado |
| `suspended`, `closed` ou `provisioning` | `failed` com `KUMI-0013` e o estado em `failure.detail` (`tenant is suspended`) |
| `active` sem o `kura` no contrato, ou com `usage_blocked` | `failed` com `KUMI-0003` ou `KUMI-0016` |
| registro velho | vale o último estado conhecido, como na requisição |
| registro ainda não carregado, ou tenant ausente dele | continua `scheduled`: a rodada para com erro no log, sem avançar `kura_scheduler_last_success_timestamp_seconds`, e ele é lançado quando o tenant voltar ao registro como `active` |

- **Volta da suspensão:** o que venceu durante ela está `failed` e não é lançado. Suspenso, o cliente não consegue cancelar nada pela API; lançar tudo na volta moveria dinheiro numa data que ele não escolheu e que talvez já tenha pago por outro meio. Ele vê o motivo no agendamento e no evento `kura.scheduled_transaction.failed.v1`, e agenda de novo o que ainda quiser, com outro `external_id`. O que vence depois da volta é lançado normalmente.
- **Suspensão durante uma rodada:** o lançamento já admitido termina, como uma requisição já admitida; o próximo agendamento falha.
- **Agendador parado durante toda a suspensão:** nada marcou o agendamento como `failed`, e ele é lançado com atraso, como depois de qualquer parada do worker.

| Variável | Uso |
|---|---|
| `KURA_SCHEDULER_INTERVAL` | intervalo entre rodadas de cada tenant, padrão `5s` |
| `KURA_SCHEDULER_BATCH` | máximo de agendamentos por tenant por rodada, padrão 500 |

Métricas (OTLP), por `tenant_id`: `kura_scheduled_transactions_total{outcome}` (`posted` ou `failed`), `kura_scheduled_overdue_seconds` (há quanto tempo venceu o agendamento mais antigo ainda `scheduled`; 0 sem nenhum) e `kura_scheduler_last_success_timestamp_seconds`. Alertas sugeridos (as regras ainda não estão versionadas):

- `KuraScheduledOverdue` (atraso acima de 60s por 5m): veja no log do `core-kura-scheduler-worker` o `post scheduled transaction failed` com o `scheduled_transaction_id`. Banco fora do ar some sozinho quando ele volta; outro erro é bug: abra card com o id.
- `KuraSchedulerStale` (nenhuma rodada sem erro em 10 minutos, ou métrica ausente): o worker parou, não sobe, não alcança o banco ou não acha o tenant no registro (o log diz qual). Confira o pod, o `DATABASE_URL` e o `/readyz`.
## Fechamento diário

Cada ledger tem um fuso IANA (`timezone` no `POST /kura/v1/ledgers`, padrão `UTC`, imutável; migração `catalog/00009`). Nome fora da base IANA, ou `Local`, é `KUMI-0001` no campo `timezone`. O binário embute a base (`time/tzdata`), então não depende do sistema da imagem. Ledger anterior à coluna fica em `UTC`, e o lado de leitura responde `UTC` para o evento antigo sem o campo.

O worker `KURA_WORKERS=closing` roda um loop por tenant, como o `holds`. A cada `KURA_CLOSING_INTERVAL`, fecha de cada ledger o próximo dia ainda aberto cujo fim, no fuso do ledger, passou há pelo menos `KURA_CLOSING_DELAY`. O primeiro dia é o da criação do ledger; dias sem movimento fecham também, `balanced` e vazios. Atrasado, o worker alcança um dia por vez, do mais antigo, até chegar no presente. O dia tem 23 ou 25 horas na troca de horário.

- Um dia por transação (`REPEATABLE READ`, `statement_timeout` de `KURA_CLOSING_TIMEOUT`), com `pg_try_advisory_xact_lock` por tenant e ledger: duas réplicas não fecham o mesmo ledger juntas; quem perde pula para a próxima volta. A chave `(tenant, ledger, dia)` de `daily_closes` nunca é recalculada: dia fechado fica fechado.
- O fechamento lê a verdade (`transactions`, `entries`, `operations` do intervalo do dia) e confere: `zero_sum` (débitos iguais a créditos por asset, `noted` à parte), `entries_match_operations` (o que as entries movem bate com o delta das operations de cada saldo), `version_chain` (versões contíguas, cada `before` igual ao `after` anterior) e `opening_matches_previous_close` (abertura igual ao fechamento anterior do saldo). Qualquer divergência deixa o dia `unbalanced` e grava cada uma em `daily_close_discrepancies`. O dia fecha mesmo assim: a divergência é o relatório, não um erro.
- Grava `daily_closes`, `daily_close_assets`, `daily_close_balances` (um por saldo movido no dia, com abertura, fechamento, débitos, créditos e versões) e `daily_close_discrepancies` (migração `ledger/00009`), e publica na mesma transação os eventos do tópico `kura.daily_close.v1` (`aggregate_id = <ledger_id>:<dia>`).
- O lado de leitura (migração `read/00005`) só mostra um dia quando chegaram o resumo e todas as partes de saldos, em qualquer ordem. `GET /kura/v1/ledgers/{ledger_id}/closes` (`from`/`to` inclusivos, do mais novo para o mais antigo), `GET /kura/v1/ledgers/{ledger_id}/closes/{day}` (404 enquanto o dia não fechou) e `GET .../closes/{day}/balances` (`account_id`, `asset`) são da superfície query.

| Variável | Uso |
|---|---|
| `KURA_CLOSING_INTERVAL` | intervalo entre rodadas de cada tenant, padrão `1m` |
| `KURA_CLOSING_DELAY` | espera depois do fim do dia antes de fechar, padrão `5m`, para o lançamento em voo terminar |
| `KURA_CLOSING_TIMEOUT` | `statement_timeout` de cada dia, padrão `5m` |

Métricas (OTLP), por `tenant_id`: `kura_daily_close_lag_seconds` (há quanto tempo o ledger mais atrasado deveria ter fechado o próximo dia; 0 em dia), `kura_daily_close_unbalanced_total` e `kura_closing_last_success_timestamp_seconds`. Alertas sugeridos (as regras ainda não estão versionadas):

- `KuraDailyCloseLate` (atraso acima de 1h por 5m): veja no log do `core-kura-closing-worker` o `daily close failed` com `ledger_id`. Timeout num dia muito grande: suba `KURA_CLOSING_TIMEOUT`. Banco fora do ar some sozinho quando ele volta.
- `KuraDailyCloseUnbalanced` (algum dia fechou `unbalanced`): a verdade diverge. Leia `GET .../closes/{day}` ou `daily_close_discrepancies` do dia, e abra incidente com o ledger, o dia e as divergências. Não corrija o dia: ele não é recalculado.
- `KuraClosingStale` (nenhuma rodada sem erro em 10 minutos, ou métrica ausente): o worker parou, não sobe ou não alcança o banco. Confira o pod e o `DATABASE_URL`.

## Tarifas (KUM-25)

Cada rota pode ter um pacote de tarifas por tenant (`PUT /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees`), versionado como a rota: cada `PUT` publica uma versão nova, `DELETE` publica uma versão `inactive`, e `GET .../fees/versions/{fee_version}` lê uma versão antiga. O módulo é `internal/fees`. O ledger fala com ele só por `feesapi.Schedule`. As tabelas `fee_packages` e `fee_usage` ficam no schema do catálogo e são do módulo de tarifas.

- Um lançamento ou commit de hold por rota recebe as pernas de tarifa (`kind = fee`) depois das pernas da rota, na mesma transação. O piso de saldo é checado uma vez no fim: se não houver saldo para principal + tarifa, nada é lançado (`KURA-0001`).
- Cálculo, só com inteiros: a faixa é a última com `from_amount <= amount`; tarifa = `fixed` + `amount * basis_points / 10000` arredondado meio para cima (resto `>= 5000` sobe 1); depois `minimum`/`maximum` (0 = sem limite). Tarifa 0 não gera perna; estouro de int64 é `KURA-0013`.
- Isenções: a conta debitada em `account_ids`, ou o titular dela em `holder_ids`, não paga e não conta uso. `free_per_month = N`: os N primeiros lançamentos por (ledger, rota, conta debitada, mês UTC) não pagam. Só lançamento efetivo conta uso; simulação e `noted` só leem.
- No commit de hold, as pernas de tarifa saem do saldo disponível, não do reservado, e não contam para o limite `KURA-0012`.
- `POST .../fees/simulation` roda o mesmo caminho do lançamento (rota, tarifas, validação, contas) dentro de uma transação que não grava nada, e devolve as pernas que o lançamento teria.
- Pacote que debita ou credita um `account_param` que a última versão da rota não tem é `KURA-0023`; conta ou asset fixo que não existe no ledger é `KURA-0008`/`KURA-0009` como no resto do catálogo.

## Estorno, grupos e lançamento noted

`POST /kura/v1/transactions/{transaction_id}/reversal` (exige `Idempotency-Key`) grava uma transação nova, `type = reversal`, com `reversal_of` apontando para a original. A original não muda no banco (cabeçalho imutável).

- Sem `legs`, estorna tudo o que ainda resta da original. Com `legs` (pernas da original, com a direção original), estorna só esses valores: estorno parcial. As pernas precisam continuar somando zero por asset (`KURA-0004`) e cada uma precisa existir na original (`KUMI-0001`).
- Limite: o que já foi estornado de cada (conta, asset, balance_key, direção) nunca passa do valor da original (`KURA-0018`). Com tudo estornado, um novo estorno é `KURA-0006`. Só `posting` e `hold_commit` são estornáveis; estornar um estorno ou um `noted` é `KURA-0007`.
- Passa pelo mesmo núcleo do lançamento: contas abertas, ordem de lock, saldo antes/depois e versão por perna, e a mesma checagem de saldo/overdraft (`KURA-0001` se o lado que devolve não tem saldo).
- Concorrência: um advisory lock por (tenant, transação original) serializa os estornos dela, e o que resta é recalculado dentro do lock a partir das entries dos estornos já gravados. Estornos parciais simultâneos nunca passam do original.
- Eventos: `kura.transaction.created.v1` do estorno e `kura.transaction.reversed.v1` da original a cada estorno, com `reversals`, `reversed_amount` por entry, `version = 1 + número de estornos` e `reversed_by` quando fica totalmente estornada. O projetor troca o corpo da original e não reaplica as pernas; o extrato traz `group_id`, `reversal_of`, `reversed_by` e `reversed_amount` por entrada, lidos do corpo da transação projetada.

`group_id` (UUID escolhido pelo cliente) em `POST /kura/v1/transactions` e no commit de hold liga as transações de uma mesma operação de negócio. O servidor só grava e devolve; o estorno herda o grupo da original.

`noted: true` em `POST /kura/v1/transactions` só registra: valida pernas, ledger, assets e contas abertas, grava as entries sem operations, não trava nem muda saldo e não checa overdraft. Responde `type = noted`, com entries sem `balance_before`, `balance_after` e `version`, e publica `kura.transaction.created.v1`. Nunca aparece no extrato nem no saldo; só por id.

## Banco

As migrações ficam em [`migrations/`](migrations/README.md), embutidas no binário, e rodam com `core-kura migrate up` (`make migrate`). `core-kura migrate status` (`make migrate-status`) mostra o estado por schema. A API não migra ao subir: no cluster, um Job roda `core-kura migrate up` com a mesma imagem. O `migrate up` roda uma vez, nos schemas do produto (`DATABASE_SCHEMA`), e não depende de nenhum tenant: tenant novo não exige nada no banco (ADR 21). Execuções simultâneas no mesmo banco se revezam por um advisory lock do goose.

| Variável | Uso |
|---|---|
| `DATABASE_URL` | para o `migrate`: role que cria schema |
| `DATABASE_MIGRATION_URL` | para o `migrate`: substitui `DATABASE_URL` (no perfil `local`, o dono `kumi` no banco `kura_<usuário>`) |
| `DATABASE_CREATE_IF_MISSING` | `true` cria o banco de `DATABASE_MIGRATION_URL`/`DATABASE_URL` se faltar (só no perfil `local`) |
| `DATABASE_APP_ROLE` | para o `migrate`: role que recebe os `GRANT` (opcional) |
| `DATABASE_JOBS_ROLE` | para o `migrate`: role de `KURA_JOBS_DATABASE_URL`, que recebe os mesmos `GRANT` (opcional). Superuser, `BYPASSRLS` ou herdeiro do dono é recusado, como no `DATABASE_APP_ROLE` |
| `DATABASE_SCHEMA` | base dos schemas do produto, padrão `kura`; até 55 caracteres `[a-z0-9_]`. O `migrate`, a API, os workers e os comandos leem a mesma variável |

Isolamento por tenant (ADR `07`): toda tabela e partição com dado de tenant tem `FORCE ROW LEVEL SECURITY` e a política `tenant_id = NULLIF(current_setting('kumi.tenant_id', true), '')::uuid`. A `kumi-store` faz `set_config('kumi.tenant_id', <tid do token>, true)` (o `SET LOCAL`) no início de cada transação; sem ele, a transação não vê nem grava nada, também numa conexão reaproveitada do pool.

O produto tem um nome base (`<base>` = `DATABASE_SCHEMA`) e quatro schemas: `<base>_holders`, `<base>_catalog`, `<base>_ledger` e `<base>_read` (modelo de leitura, gravado só pelo projetor). Todos os tenants ficam nas mesmas tabelas, e quem os separa é o RLS acima (ADR 21).

## Registro de tenants do Kanri (KUM-119, ADR 13 e 21)

O registro em memória da `kumi-tenancy` (`registry`) é a única fonte de tenants. Ele é alimentado pelo Kanri (`kafka`, tópico `kanri.tenant.v1`) ou por um `tenants.json` (`file`: BYOC, dev e testes), e roda em todo processo, de API ou de worker. Sem `TENANCY_FEED`, o Kura não sobe.

- **Requisição:** o `Gate` do registro admite o tenant do token.
- **Workers que passam por todos os tenants** (`relay`, `holds`, `scheduler`, `closing`): um loop por tenant do registro, em qualquer status, até o tombstone, menos os de `kind` `byoc` (o Kura dele roda na instalação do cliente) e `platform` (a própria Kumi). O `tenants.json` do cliente nunca leva `kind`, então lá o mesmo tenant tem todos os loops (ADR 39 e 41). Um tenant suspenso ainda tem outbox a publicar, holds a vencer (o que devolve saldo) e dias a fechar; quem recusa escrita nova é o `Gate`, e o `scheduler` o consulta antes de cada lançamento ([Lançamentos agendados](#lançamentos-agendados)). Tenant novo ganha loop em até `KURA_TENANT_SCAN_INTERVAL`, sem reiniciar.
- **Eventos consumidos** (projetor, `reproject`): o tenant é o `tid` do envelope, sem consulta ao registro. Um evento escrito antes de uma suspensão continua sendo projetado.
- O worker `partitions` não usa a lista: as partições são do produto, não do tenant.

| Resposta | Quando |
|---|---|
| 401 `KUMI-0013` | tenant desconhecido no registro, `provisioning`, `suspended` ou `closed` |
| 403 `KUMI-0003` | o tenant não contratou o `kura` |
| 403 `KUMI-0016` | `usage_blocked` no `kura` |

| Variável | Uso |
|---|---|
| `TENANCY_FEED` | `kafka` ou `file`, obrigatória |
| `TENANCY_FEED_TOPIC`, `TENANCY_FEED_BROKERS` | tópico (padrão `kanri.tenant.v1`) e brokers (padrão `KAFKA_BROKERS`) |
| `TENANCY_FEED_FILE`, `TENANCY_FEED_RELOAD_EVERY` | arquivo (padrão `/etc/kumi/tenancy/tenants.json`) e releitura (padrão `60s`) |
| `KURA_TENANT_SCAN_INTERVAL` | a cada quanto os workers procuram tenant novo no registro (padrão `5s`) |

O `/readyz` só passa depois de o registro carregar (`tenant-registry`). O tópico precisa existir compactado e com uma partição; sem isso o processo não fica pronto, e com a configuração errada ele não sobe. O produto do registro é fixo: `kura`.

## Lado de leitura (KUM-27)

Módulo `internal/projection`. O projetor consome com o consumer do `kumi-events` (grupo `core-kura-projector`) e grava no `<base>_read`, no tenant do evento:

| Tabela | Conteúdo |
|---|---|
| `inbox` | `(consumer, event_id)` aplicados; gravado na mesma transação do efeito (dedup por `ce-id`). O worker `projector` apaga, a cada hora, as linhas com mais de 60 dias |
| `transactions` | o payload do evento por id; só troca por uma `version` maior |
| `statement_entries` | uma linha por perna e versão do saldo `(conta, asset, balance_key)` |
| `balance_changes` | cada efeito de um evento num saldo, por versão e horário: base do saldo em data |
| `balances` | saldo atual: `posted`, `on_hold`, `version`, `overdraft_limit` |
| `holds` | o payload do hold por id, com `account_id`, `status` e `external_id` para os filtros; só troca por uma `version` maior |
| `scheduled_transactions` | o payload do agendamento por id, com `ledger_id`, `status` e `external_id` para os filtros; só troca por uma `version` maior |
| `ledgers`, `assets`, `accounts`, `holders` | o payload do evento do recurso, com as colunas dos filtros de `GET`; só troca por uma `version` maior |
| `route_versions`, `fee_package_versions` | uma linha por versão de rota e de pacote de tarifas; a atual é a maior |

- Cada evento traz o estado do que mudou (`balance_after` da perna, `balance_version` do hold), então aplicar não depende da ordem de chegada. Tópicos diferentes não têm ordem entre si.
- A `version` de um saldo só avança por versões contíguas. Uma versão que chega antes da anterior fica em `balance_changes` e aparece quando a lacuna fecha. O extrato só mostra até essa versão.
- No commit de hold, a mesma versão recebe dois eventos: `posted` vem de `kura.transaction.created.v1` e a liberação do `on_hold`, de `kura.hold.committed.v1`. Entre a chegada de um e do outro, a versão já aparece e um dos dois campos ainda está atrasado. Criar e cancelar hold sobem a versão só com o evento de hold (a transação interna não é publicada). Num commit com mais de uma perna no saldo reservado, a liberação entra na versão da última perna (`hold.balance_version`), não na da primeira; como todas têm o mesmo horário, o saldo atual e o saldo em data não mudam.
- `min_version` compara com a `version` do saldo (saldos, extrato) ou do recurso (transação, hold, ledger, asset, conta, rota, pacote de tarifas, titular). Abaixo dela, ou recurso ainda não projetado, a resposta é 409 `KURA-0026` com `Retry-After: 1`. Sem `min_version`, um recurso ainda não projetado responde 404.
- Ler o que acabou de escrever: use o corpo da resposta da escrita ou mande a `version` dela como `min_version` (descrito no contrato, seção *Reading after a write*).
- As listas por id (`ledgers`, `assets`, `accounts`, `holders`, `transactions`, `holds`, `scheduled_transactions`) vêm da mais nova para a mais antiga (ids UUIDv7); `routes` vem por código.
- `?at=` (RFC 3339) em `GET /balances` e `GET /balances/{asset}` responde o saldo naquele instante. O `overdraft_limit` é sempre o atual. O parâmetro entra no contrato por outra sessão; até lá, o extrato com `to` também mostra o saldo histórico (`balance_after` da entrada mais nova).
- **Banco de leitura fora do ar:** o projetor segura o evento e tenta de novo, de 200ms a 10s, até o banco voltar (`kumi.events.waiting`). Nada vai para a DLQ por isso. Um erro desconhecido vai depois de 5 tentativas (`kumi.events.failures`, `kumi.events.dead_letters`). O `/readyz` falha pela checagem do Postgres e o `/healthz` continua bom.
- `kura_projection_lag_seconds{aggregate_type}`: tempo entre a gravação do evento na outbox (`ce_time`) e a aplicação. Exportado por OTLP para o Prometheus.

### Reprojeção

```bash
core-kura reproject --tenant <tenant_id>
```

Apaga as linhas do tenant no `<base>_read` (inbox incluída) e relê os tópicos do começo até o fim que tinham ao iniciar. Pode rodar com o projetor ligado: a limpeza trava as tabelas até terminar, e os dois gravam na mesma inbox, então cada evento é aplicado uma vez.

**Limite:** os tópicos têm retenção de 7 dias. O comando recusa rodar se algum tópico já perdeu o começo (offset inicial maior que zero), porque reconstruir a partir dele perderia histórico sem aviso. Reprojetar além da retenção pede um snapshot da verdade (`operations` e `transactions`) ou tópicos sem retenção; fica para um card próprio.

## Partições mensais

`transactions`, `entries` e `operations` do `<base>_ledger` são particionadas por mês em UTC, com uma partição `DEFAULT`. A migração inicial cria até 2027-12. Daí em diante, quem cria é o `core-kura partitions ensure`, que roda no worker `KURA_WORKERS=partitions` ao subir e depois a cada `KURA_PARTITION_INTERVAL`.

- Nos schemas do produto (`DATABASE_SCHEMA`, os mesmos do `migrate`), sem lista de tenants, cria os meses que faltam do mês atual até `KURA_PARTITION_HORIZON_MONTHS` à frente. Toda partição nova recebe RLS ligado e forçado, a política `<partição>_tenant` copiada da tabela-mãe e os mesmos `GRANT`. Rodar de novo não cria nada.
- Cada partição é criada na sua própria transação, com `lock_timeout` de 5s e um advisory lock por tabela-mãe, então dois processos ao mesmo tempo não colidem.
- Criar tabela pede um role dono das tabelas, e o `kura_app` não tem DDL. Por isso o worker usa `KURA_PARTITIONS_DATABASE_URL` e roda num deployment próprio, não no `outbox-worker`.

| Variável | Uso |
|---|---|
| `KURA_PARTITIONS_DATABASE_URL` | worker `partitions`: role dono das tabelas (o mesmo do `migrate`) |
| `KURA_PARTITION_HORIZON_MONTHS` | meses à frente do atual, padrão 6 (também no comando) |
| `KURA_PARTITION_INTERVAL` | intervalo entre execuções, padrão `24h` |

Na mão, com `DATABASE_URL` apontando para o role do `migrate`: `core-kura partitions ensure`. O comando imprime, por tabela, o horizonte, as linhas na `DEFAULT`, as partições criadas e as bloqueadas.

| Métrica (OTLP) | Alerta sugerido |
|---|---|
| `kura_partition_horizon_months{schema,table}`: meses depois do atual cobertos sem buraco; `-1` quando o mês atual não tem partição | `KuraPartitionHorizonShort`: menor que 3 por 1h |
| a mesma, ausente | `KuraPartitionMetricsAbsent`: 30 minutos sem a série, ou seja, worker parado ou sem exportar |
| `kura_partition_last_success_timestamp_seconds`: última execução sem erro | `KuraPartitionMaintenanceStale`: mais de 2 dias (2 × o intervalo padrão) sem sucesso |
| `kura_partition_default_rows{schema,table}`: linhas na `DEFAULT`, de todos os tenants, pela contagem do `ANALYZE` que o worker roda nela | `KuraPartitionDefaultHasRows` (critical): maior que 0 por 10 minutos |

### Runbook: linhas na `DEFAULT`

Uma linha cai na `DEFAULT` quando chega com um `created_at` de um mês sem partição. Enquanto ela estiver lá, o Postgres recusa criar a partição daquele mês (`23514`): o worker registra a partição como bloqueada, cria os outros meses e mantém o alerta. A saída é tirar as linhas da `DEFAULT`, criar a partição e devolver as linhas.

1. Veja o mês e o tamanho: `SELECT date_trunc('month', created_at AT TIME ZONE 'UTC'), count(*) FROM <base>_ledger.transactions_default GROUP BY 1;` (o mesmo para `entries_default` e `operations_default`). Use um role superuser ou com `BYPASSRLS`, porque o RLS forçado esconde as linhas até do dono da tabela.
2. Pare as escritas (escale o `core-kura-ledger-api` para 0), porque entre os passos 3 e 5 as linhas ficam fora do ledger.
3. Numa transação, copie as linhas do mês para um schema de manutenção e apague-as da `DEFAULT`, sempre de `operations` para `transactions`, por causa das FKs:

   ```sql
   BEGIN;
   CREATE SCHEMA kura_maintenance;
   CREATE TABLE kura_maintenance.transactions AS SELECT * FROM <base>_ledger.transactions_default WHERE created_at >= '<mês> 00:00:00+00' AND created_at < '<mês seguinte> 00:00:00+00';
   CREATE TABLE kura_maintenance.entries      AS SELECT * FROM <base>_ledger.entries_default      WHERE created_at >= '<mês> 00:00:00+00' AND created_at < '<mês seguinte> 00:00:00+00';
   CREATE TABLE kura_maintenance.operations   AS SELECT * FROM <base>_ledger.operations_default   WHERE created_at >= '<mês> 00:00:00+00' AND created_at < '<mês seguinte> 00:00:00+00';
   DELETE FROM <base>_ledger.operations_default   WHERE created_at >= '<mês> 00:00:00+00' AND created_at < '<mês seguinte> 00:00:00+00';
   DELETE FROM <base>_ledger.entries_default      WHERE created_at >= '<mês> 00:00:00+00' AND created_at < '<mês seguinte> 00:00:00+00';
   DELETE FROM <base>_ledger.transactions_default WHERE created_at >= '<mês> 00:00:00+00' AND created_at < '<mês seguinte> 00:00:00+00';
   COMMIT;
   ```

4. Rode `core-kura partitions ensure`: agora ele cria o mês, com RLS e política.
5. Devolva as linhas pela tabela-mãe, na ordem inversa, e apague o schema:

   ```sql
   BEGIN;
   INSERT INTO <base>_ledger.transactions SELECT * FROM kura_maintenance.transactions;
   INSERT INTO <base>_ledger.entries      SELECT * FROM kura_maintenance.entries;
   INSERT INTO <base>_ledger.operations   SELECT * FROM kura_maintenance.operations;
   DROP SCHEMA kura_maintenance CASCADE;
   COMMIT;
   ```

6. Religue as escritas e confira que `kura_partition_default_rows` voltou a 0 e o alerta resolveu.

Esse roteiro é o mesmo SQL do teste de integração `TestRowsInDefaultBlockTheirMonthUntilMovedOut`. O RLS forçado esconde as linhas até do dono da tabela, então a métrica não conta com `count(*)`: o worker roda `ANALYZE` na `DEFAULT` e lê o `reltuples`, que o `ANALYZE` calcula vendo as linhas de todos os tenants. Enquanto a `DEFAULT` cabe inteira na amostra do `ANALYZE` a contagem é exata; acima disso é uma estimativa, o que basta para um alerta de "maior que 0".

`make migrate-lint` roda o [Squawk](https://github.com/sbdchd/squawk) nas migrações. Na primeira vez, baixa o binário oficial do release do GitHub para `bin/`, conferindo o sha256.

## Build fora do workspace

O `go.mod` pede as libs pela versão publicada. Rode com `GOWORK=off`, como o CI:

```bash
GOWORK=off make build lint test
```

A imagem `ghcr.io/kumi-blocks/kura` sai do `Dockerfile` pelo workflow `cd` do repositório `tools`: `:develop` e `:<sha>` nos merges na `develop`, `:X.Y.Z` no release pela `main`.

## Release

Abra um PR da `develop` para a `main` com o título `Release X.Y.Z` (seção "Release" do README do repositório `tools`).

O job `release / version` confere a versão contra o contrato:
- `make api-breaking` contra a última tag `v*`: uma quebra exige major, ou minor enquanto a versão for 0.x;
- mudança em `api/` exige pelo menos minor;
- nenhum `go.mod` pode usar pseudo-versão de lib da `kumi-blocks`.

No merge, sem passo manual, a esteira:
- cria a tag `vX.Y.Z` e a release do GitHub;
- marca a imagem `ghcr.io/kumi-blocks/kura` da `develop` com `X.Y.Z`;
- grava a versão no `kumi-gitops`;
- abre no `kumi-api-docs` o PR do contrato do bloco `kura`.

## ADRs

- [04: planos, cotas, rate limit, medição de uso e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/04-planos-cotas-licenca.md)
- [07: isolamento dos dados por tenant](https://github.com/kumi-blocks/architecture/blob/develop/adr/07-dados-isolamento-por-tenant.md)
- [08: eventos internos e streaming de eventos para o cliente](https://github.com/kumi-blocks/architecture/blob/develop/adr/08-eventos-e-streaming.md)
- [10: documentação de API](https://github.com/kumi-blocks/architecture/blob/develop/adr/10-documentacao-de-api.md)
- [11: índices nas tabelas particionadas do Kura](https://github.com/kumi-blocks/architecture/blob/develop/adr/11-indices-em-tabelas-particionadas-do-kura.md)
- [13: Kanri e o registro de tenants nos produtos](https://github.com/kumi-blocks/architecture/blob/develop/adr/13-kanri-e-registro-de-tenants.md)
- [16: rotação, audiência por recurso, DPoP e MFA nos escopos de dinheiro](https://github.com/kumi-blocks/architecture/blob/develop/adr/16-seguranca-do-token-rotacao-audiencia-dpop-mfa.md)
- [20: Kura, API gerada do código, com rate limit e licença](https://github.com/kumi-blocks/architecture/blob/develop/adr/20-kura-api-gerada-rate-limit-licenca.md)
- [21: fim do Hashira, tenants pelo Kanri e RLS nos produtos](https://github.com/kumi-blocks/architecture/blob/develop/adr/21-fim-do-hashira-tenants-pelo-kanri-e-rls-nos-produtos.md)
- [23: Kiroku, a trilha de auditoria do cliente](https://github.com/kumi-blocks/architecture/blob/develop/adr/23-kiroku-trilha-de-auditoria-do-cliente.md)
- [32: escopos, profiles e áreas do console](https://github.com/kumi-blocks/architecture/blob/develop/adr/32-escopos-perfis-e-areas-do-console.md)
- [39: licença emitida, renovada e guardada pelo Kanri](https://github.com/kumi-blocks/architecture/blob/develop/adr/39-licenca-emitida-e-guardada-pelo-kanri.md)
- [40: MFA recente imposta pela API](https://github.com/kumi-blocks/architecture/blob/develop/adr/40-mfa-recente-imposta-pela-api.md)
- [41: Nagare e Kiroku são extensões que o cliente liga e desliga](https://github.com/kumi-blocks/architecture/blob/develop/adr/41-nagare-e-kiroku-sao-extensoes.md)
