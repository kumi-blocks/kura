# core-kura

Binário do bloco Kura (ledger, fees, titulares). Um binário, vários deployments (ADR-0004); `RUN_MODE=all` com os dois seletores completos serve para dev e BYOC pequeno.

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
| `core-kura-provisioner-worker` | `worker` | `KURA_WORKERS=provisioner` | prepara tenant novo pedido pelo Hashira ([Tenants pelo Hashira](#tenants-pelo-hashira-kum-14)) |

Os padrões são `write` e `relay`. No contrato, todo GET é `x-kumi-surface: query` e todo outro método é `write`; o `make api-lint` (alvo `api-surfaces`) e a leitura do contrato no boot recusam um contrato fora dessa regra. É ela que deixa o Envoy rotear só pelo método: GET em `/kura/` vai para a query-api, o resto para a ledger-api (KUM-67).

`make build`, `make test`, `make test-integration`, `make lint`, `make run`.

## Contrato (`api/openapi/kura.v1.yaml`)

O contrato sai do código (ADR 10, piloto no ADR 12): as operações são registradas com o huma em `internal/*/httpapi/operations.go`, os corpos ficam em `internal/apitypes` e os códigos `KURA-*` em `internal/errcodes`. `core-kura openapi` imprime o documento que o processo serve; `api/openapi/kura.v1.yaml` é o snapshot commitado, e o teste `TestCommittedSpecIsWhatTheCodeServes` falha quando os dois divergem (`make openapi` regrava). A política de escopo de cada rota, a página de docs e o CI de contrato (`openapi.yml`) leem esse documento.

| Comando | O que faz |
|---|---|
| `make openapi` | regrava o snapshot a partir do código |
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
| token emitido antes de uma revogação do tenant, do `sub` ou do `client_id` (`kagi.access.revoked`) | 401 `KUMI-0002` |
| escopo de dinheiro (`kura:transactions:write`, `kura:holds:write`) com token que não é DPoP, ou de pessoa sem MFA (ADR 16) | 401 `KUMI-0002`, `WWW-Authenticate: DPoP error="invalid_token"`, `"invalid_dpop_proof"` ou `"insufficient_user_authentication"` |
| tenant acima da cota (`RATELIMIT_DEFAULT_*`, chave `tid:kura`) | 429 `KUMI-0012` |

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
| `kura:balances:write` | `PUT /kura/v1/accounts/{account_id}/balances/{asset}` (limite de cheque especial) |
| `kura:statements:read` | `GET /kura/v1/accounts/{account_id}/statement` |
| `kura:transactions:read` | `GET /kura/v1/transactions`, `GET /kura/v1/transactions/{transaction_id}`, `GET /kura/v1/scheduled-transactions`, `GET /kura/v1/scheduled-transactions/{scheduled_transaction_id}` |
| `kura:transactions:write` | `POST /kura/v1/transactions`, `POST /kura/v1/transactions/{transaction_id}/reversal`, `POST /kura/v1/scheduled-transactions`, `POST /kura/v1/scheduled-transactions/{scheduled_transaction_id}/cancel` |
| `kura:holds:read` | `GET /kura/v1/holds`, `GET /kura/v1/holds/{hold_id}` |
| `kura:holds:write` | `POST /kura/v1/holds`, `POST /kura/v1/holds/{hold_id}/commit`, `POST /kura/v1/holds/{hold_id}/cancel` |
| `kura:routes:read` | `GET /kura/v1/ledgers/{ledger_id}/routes`, `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}`, `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/versions/{route_version}` |
| `kura:routes:write` | `POST /kura/v1/ledgers/{ledger_id}/routes`, `PUT /kura/v1/ledgers/{ledger_id}/routes/{route_code}`, `DELETE /kura/v1/ledgers/{ledger_id}/routes/{route_code}` |
| `kura:fees:read` | `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees`, `GET /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees/versions/{fee_version}` |
| `kura:fees:write` | `PUT` e `DELETE /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees`, `POST /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees/simulation` |

Escrita não implica leitura: peça os dois quando precisar. Rota sem escopo no contrato responde 403; `TestRoutePolicyComesFromTheGeneratedSpec` fixa as rotas e os escopos.

A ordem em cada rota é a do ADR 02: token, escopo, tenant e rate limit (`RATELIMIT_BACKEND` `memory` ou `valkey`, com falha aberta; sem `RATELIMIT_DEFAULT_RPS` nada é limitado).

### Licença

O processo não sobe sem licença válida para o produto `kura` (`kumi-license`), em todo modo de execução. Licença vencida sobe; aí só a criação de ledger é recusada (`403 KUMI-0017`) e o `migrate up` também recusa. O caminho do dinheiro (lançamentos, holds, estornos, agendamentos), as leituras e o resto do catálogo seguem (ADR 04). O arquivo é relido a cada `LICENSE_CHECK_EVERY` e a métrica é `kumi.license.days_remaining`.

As chaves confiáveis vêm do binário. Enquanto a chave do Kanri não está no `trusted_keys.json` do `kumi-license`, só um binário compilado com `-tags kumi_dev` (`make build-dev`, `make run`) sobe, confiando também nas chaves de `LICENSE_DEV_TRUSTED_KEYS_FILE`. Para rodar local, aponte `KUMI_LICENSE_DIR` para a pasta com `license.jwt` e `trusted_keys.json`.

Local: o compose sobe o `dev-issuer` (só dev, chave pública por construção) e `make token` na raiz emite um token. Com `make run`, o Kura valida tokens do `dev-issuer` do ambiente de dev.

## Perfis e `make run`

O perfil vem de `KUMI_ENV` (`kumi-runtime`): `config/<perfil>.env` preenche o que o ambiente ainda não define, e variável de ambiente sempre vence.

| Perfil | Onde roda | Arquivo |
|---|---|---|
| `local` | na sua máquina, com a infra do ambiente de dev (nenhum container local) | [`config/local.env`](config/local.env) |
| `dev` | no cluster k3s de dev; o chart define `KUMI_ENV=dev` e sobrescreve o que precisar | [`config/dev.env`](config/dev.env) |
| (vazio) | testes e compose: só variáveis de ambiente | - |

```bash
export KUMI_DEV_HOST=<host do ambiente de dev>
```

```bash
make run
```

`make run` roda com `KUMI_ENV=local`: cria (se faltar) e migra o banco `kura_<usuário>` no Postgres de dev e sobe API (`write,query` em `:8120`, admin em `:8122`) e workers `relay`, `projector` e `partitions`. Não precisa de Docker.

- **Isolamento:** `KUMI_DEV_USER` (padrão: o usuário do sistema, em minúsculas e só `[a-z0-9_]`) dá o banco `kura_<usuário>` e o sufixo `-<usuário>` nos consumer groups (`KAFKA_GROUP_SUFFIX`). O processo local nunca migra o banco do Kura implantado nem tira mensagens dos grupos dele.
- **Tópicos são compartilhados:** os nomes dos tópicos fazem parte do contrato e vão gravados no outbox, então o local publica e consome nos mesmos `kura.*.v1` do dev. Os eventos de quem roda local chegam aos consumidores do dev (e vice-versa, no seu banco local); no ambiente de dev isso é aceitável e os consumidores deduplicam por id de evento.
- **Portas** usadas em `${KUMI_DEV_HOST}`: Postgres `5432`, Redpanda (listener externo) `19092`, OTel Collector `4318`, Hashira `8100`, `dev-issuer` `8085`.
- `make migrate` e `make migrate-status` também usam `KUMI_ENV=local` por padrão; `KUMI_ENV= make migrate` volta a usar só o ambiente.

## Execução

| Variável | Uso |
|---|---|
| `AUTH_JWKS_URL` | JWKS só com as chaves do access token: `/.well-known/access-token-jwks` do Kagi (ADR `06`); obrigatória nas superfícies de API |
| `AUTH_ISSUER` | valor exato do claim `iss` |
| `AUTH_AUDIENCE` | valor que o claim `aud` precisa conter (no compose, `kura`) |
| `AUTH_LEEWAY` | folga de relógio para `exp`/`nbf`, padrão `30s`, máximo `5m` |
| `AUTH_DPOP_ORIGINS` | origens públicas que o `htu` da prova DPoP pode ter, separadas por vírgula (a borda no SaaS, o gateway do cliente no BYOC). Vazia, vale o `Host` da requisição, o que só serve quando o cliente chama o Kura direto |
| `AUTH_DPOP_WINDOW` | idade máxima da prova DPoP, padrão `60s`, máximo `5m` |
| `AUTH_JWKS_REFRESH_EVERY` / `AUTH_JWKS_MIN_REFRESH_WAIT` | cache do JWKS (padrão `10m`) e intervalo mínimo entre buscas por `kid` desconhecido (padrão `30s`) |
| `AUTH_REVOCATION_BROKERS` | brokers do tópico de revogação; vazia = `KAFKA_BROKERS`. Sem nenhum dos dois, a API não sobe |
| `AUTH_REVOCATION_TOPIC` / `AUTH_REVOCATION_LOOKBACK` | tópico (`kagi.access.v1`) e janela relida na partida (`20m`). O `/readyz` só responde 200 depois de ler o tópico até o fim da janela |
| `DATABASE_URL` | role da aplicação, sem superuser, sem `BYPASSRLS` e sem ser (nem herdar) o dono das tabelas |
| `KURA_JOBS_DATABASE_URL` | workers `holds`, `scheduler` e `closing`: role próprio dos jobs que passam por todos os tenants, obrigatório para eles e diferente do `DATABASE_URL`. Também sem `BYPASSRLS`: cada transação abre no tenant da vez |
| `READ_DATABASE_URL` | lado de leitura (query-api, projetor, `reproject`); vazia = `DATABASE_URL` |
| `KAFKA_BROKERS` | obrigatória nos workers `relay` e `projector`, separada por vírgula |
| `KURA_API_SURFACES` | `write` (padrão), `query` ou `write,query` |
| `KURA_WORKERS` | `relay` (padrão), `projector`, `partitions`, `provisioner`, `holds`, `scheduler`, `closing` ou uma lista deles |
| `KAFKA_GROUP_SUFFIX` | sufixo dos consumer groups (`projector`, `provisioner`); só no perfil `local` |
| `TENANCY_*` | ver abaixo |

O worker roda um relay de outbox por tenant (`kumi-events`). Os tópicos precisam existir: o Kura não cria tópico. A imagem não tem shell: o healthcheck é `/core-kura healthcheck`, que consulta o `/readyz`.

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

No compose, o one-shot `core-kura-topics` cria esses tópicos com `rpk topic create --if-not-exists` (3 partições, 1 réplica, `cleanup.policy=delete`, retenção de 7 dias) antes da API e do worker subirem ([`deploy/compose/config/kura-topics.sh`](../../deploy/compose/config/kura-topics.sh)). O projetor consome todos os tópicos acima no grupo `core-kura-projector`. O consumer do `kumi-events` reenvia para `core-kura-projector.retry` o evento que falhou e manda para `core-kura-projector.dlq` o que não consegue aplicar (ADR 15); esses dois tópicos são do grupo, não de cada tópico de origem.

**Em produção os tópicos são do provisioner do Hashira (KUM-31)**, que define partições, réplicas e retenção por ambiente. O script do compose é só para dev.

No compose, `make up-app` sobe o modo `shared` com os tenants `tenant_acme` e `tenant_globex`, e `make up-app-single` sobe o mesmo binário em `single`.

## Holds

`POST /kura/v1/holds` move o valor de `available` para `on_hold` sem mexer em `posted`. `POST /kura/v1/holds/{hold_id}/commit` lança as pernas (o mesmo núcleo do `POST /kura/v1/transactions`, com `type = hold_commit`) e libera o hold inteiro: o que não foi capturado volta para `available`, e o hold fica `committed`, mesmo num commit parcial. `POST /kura/v1/holds/{hold_id}/cancel` devolve o valor sem lançamento. Os três exigem `Idempotency-Key`. `GET /kura/v1/holds` e `GET /kura/v1/holds/{hold_id}` são da superfície query.

- Lock em ordem fixa: hold (`FOR UPDATE`), contas (`FOR SHARE`, por id), saldos (`FOR UPDATE`, por conta, asset e chave). Um lançamento comum não trava hold, então não há ciclo com ele.
- Criar e cancelar gravam uma transação interna (`hold`, `hold_cancel`) e uma operation sem entry, com `on_hold_before/after` e a versão do saldo. O commit soma a liberação na operation da primeira perna sobre o saldo reservado.
- Hold cancelado tem `cancel_reason`: `requested` (pelo `POST .../cancel`) ou `expired` (no prazo). A coluna `holds.cancel_reason` guarda o motivo na verdade (migrações `ledger/00004` e `00005`); holds cancelados antes dela ficam sem motivo.
- Hold com `expires_at` vencido e ainda `pending`: commit ou cancel o cancelam na hora com `cancel_reason = expired`, publicam `kura.hold.expired.v1` e respondem `KURA-0003`. Sem chamada, o worker `holds` faz o mesmo ([Expiração de holds](#expiração-de-holds)).
- O commit publica também `kura.transaction.created.v1` da transação `hold_commit`.
- Commit por rota: `route_code` + `amount` (+ `route_version`, `accounts`) no lugar de `legs`, resolvido na mesma transação depois do lock do hold. As pernas da rota que levam o `amount` no sentido que diminui o saldo reservado (mesmo asset e balance_key) consomem o hold: o `account_param` delas que faltar em `accounts` recebe a conta do hold. Sem nenhuma dessas pernas na conta do hold, ou rota em outro asset, é `KURA-0022`. Taxa que debita a conta do hold sai do valor reservado (e conta para o limite `KURA-0012`); taxa em outra conta sai dela.

## Expiração de holds

O worker `KURA_WORKERS=holds` (ADR-0018) roda um loop por tenant (estáticos mais os marcados no banco; tenant novo entra sem reiniciar, a cada `KURA_TENANT_SCAN_INTERVAL`). A cada `KURA_HOLD_EXPIRY_INTERVAL`, o loop pega um hold `pending` com `expires_at <= agora` por vez, com `FOR UPDATE SKIP LOCKED`, e o cancela pelo mesmo caminho do `POST /kura/v1/holds/{hold_id}/cancel`, numa transação própria, até não sobrar nenhum ou chegar a `KURA_HOLD_EXPIRY_BATCH`.

- Commit ou cancel em andamento travam o hold antes; o worker pula esse hold e quem chegou primeiro liquida. O saldo só muda na transação que viu o hold `pending` com a linha travada, então volta uma vez só.
- Tudo está no banco: se o processo morre no meio, a transação volta atrás e a próxima volta (deste ou de outro processo) pega o hold. Duas réplicas não colidem.
- Um hold que falha (erro no log com `hold_id`) é pulado na rodada e tentado de novo na próxima; os outros seguem.

| Variável | Uso |
|---|---|
| `KURA_HOLD_EXPIRY_INTERVAL` | intervalo entre rodadas de cada tenant, padrão `5s` |
| `KURA_HOLD_EXPIRY_BATCH` | máximo de holds por tenant por rodada, padrão 500 |

Métricas (OTLP), por `db_schema`: `kura_holds_expired_total`, `kura_hold_expiry_overdue_seconds` (há quanto tempo venceu o hold mais antigo ainda `pending`; 0 sem nenhum) e `kura_hold_expiry_last_success_timestamp_seconds`. Alertas em `deploy/observability/prometheus/rules/kura-holds.yaml`:

- `KuraHoldExpiryOverdue` (atraso acima de 60s por 5m): veja no log do `core-kura-holds-worker` o `expire hold failed` com o `hold_id`. Erro de conta ou saldo do hold é bug: abra card com o `hold_id`. Banco fora do ar some sozinho quando ele volta.
- `KuraHoldExpiryStale` (nenhuma rodada sem erro em 10 minutos, ou métrica ausente): o worker parou, não sobe ou não alcança o banco. Confira o pod e o `DATABASE_URL`.

## Lançamentos agendados

`POST /kura/v1/scheduled-transactions` (exige `Idempotency-Key`) guarda um lançamento para `execute_at`: o mesmo corpo do `POST /kura/v1/transactions` (pernas, ou `route_code` + `amount` + `accounts`) mais `execute_at`, que precisa estar no futuro e no máximo 366 dias à frente (`KUMI-0001` no campo `execute_at`). Na criação o Kura valida o lançamento como se fosse lançar agora (contas, ledger, rota, tarifas, balanceamento) e recusa com o mesmo erro, sem mexer em saldo; saldo suficiente só é visto na execução. O agendamento guarda o pedido como veio: rota sem `route_version` usa a versão ativa na hora de lançar. `external_id` é único por tenant entre os agendamentos (`KUMI-0006`) e passa para a transação lançada.

- Estados: `scheduled` → `posted` | `failed` | `canceled`. A `version` começa em 1 e sobe a cada mudança.
- `POST /kura/v1/scheduled-transactions/{scheduled_transaction_id}/cancel` só cancela `scheduled`; nos outros estados responde 409 `KURA-0024`. `Idempotency-Key` é opcional: com a mesma chave, a repetição devolve a primeira resposta (`Idempotent-Replayed: true`); sem chave, o segundo cancel recebe o 409.
- `GET /kura/v1/scheduled-transactions` (filtros `ledger_id`, `status`, `external_id`; mais novo primeiro, com cursor) e `GET /kura/v1/scheduled-transactions/{scheduled_transaction_id}` (com `min_version`) são da superfície query.
- A transação lançada traz `scheduled_transaction_id` e é publicada como qualquer lançamento (`kura.transaction.created.v1`).

O worker `KURA_WORKERS=scheduler` segue o desenho da [Expiração de holds](#expiração-de-holds) (ADR-0026): um loop por tenant que, a cada `KURA_SCHEDULER_INTERVAL`, pega um agendamento `scheduled` com `execute_at <= agora` por vez, com `FOR UPDATE SKIP LOCKED`, e o lança pelo mesmo núcleo do `POST /kura/v1/transactions`, numa transação própria, até não sobrar nenhum ou chegar a `KURA_SCHEDULER_BATCH`.

- Cancel em andamento trava o agendamento antes; o worker pula e quem chegou primeiro decide. Duas réplicas não lançam o mesmo agendamento duas vezes.
- Erro de negócio no lançamento (saldo insuficiente, conta bloqueada, rota desativada, `external_id` já usado...) marca o agendamento `failed` com `failure.code` e `failure.detail`, sem mexer em saldo. Não há nova tentativa: agende de novo.
- Erro de infraestrutura (banco fora do ar) deixa o agendamento `scheduled`; ele é pulado na rodada e tentado na próxima.

| Variável | Uso |
|---|---|
| `KURA_SCHEDULER_INTERVAL` | intervalo entre rodadas de cada tenant, padrão `5s` |
| `KURA_SCHEDULER_BATCH` | máximo de agendamentos por tenant por rodada, padrão 500 |

Métricas (OTLP), por `db_schema`: `kura_scheduled_transactions_total{outcome}` (`posted` ou `failed`), `kura_scheduled_overdue_seconds` (há quanto tempo venceu o agendamento mais antigo ainda `scheduled`; 0 sem nenhum) e `kura_scheduler_last_success_timestamp_seconds`. Alertas em `deploy/observability/prometheus/rules/kura-scheduler.yaml`:

- `KuraScheduledOverdue` (atraso acima de 60s por 5m): veja no log do `core-kura-scheduler-worker` o `post scheduled transaction failed` com o `scheduled_transaction_id`. Banco fora do ar some sozinho quando ele volta; outro erro é bug: abra card com o id.
- `KuraSchedulerStale` (nenhuma rodada sem erro em 10 minutos, ou métrica ausente): o worker parou, não sobe ou não alcança o banco. Confira o pod e o `DATABASE_URL`.
## Fechamento diário

Cada ledger tem um fuso IANA (`timezone` no `POST /kura/v1/ledgers`, padrão `UTC`, imutável; migração `catalog/00009`). Nome fora da base IANA, ou `Local`, é `KUMI-0001` no campo `timezone`. O binário embute a base (`time/tzdata`), então não depende do sistema da imagem. Ledger anterior à coluna fica em `UTC`, e o lado de leitura responde `UTC` para o evento antigo sem o campo.

O worker `KURA_WORKERS=closing` (ADR-0026) roda um loop por tenant, como o `holds`. A cada `KURA_CLOSING_INTERVAL`, fecha de cada ledger o próximo dia ainda aberto cujo fim, no fuso do ledger, passou há pelo menos `KURA_CLOSING_DELAY`. O primeiro dia é o da criação do ledger; dias sem movimento fecham também, `balanced` e vazios. Atrasado, o worker alcança um dia por vez, do mais antigo, até chegar no presente. O dia tem 23 ou 25 horas na troca de horário.

- Um dia por transação (`REPEATABLE READ`, `statement_timeout` de `KURA_CLOSING_TIMEOUT`), com `pg_try_advisory_xact_lock` por tenant e ledger: duas réplicas não fecham o mesmo ledger juntas; quem perde pula para a próxima volta. A chave `(tenant, ledger, dia)` de `daily_closes` nunca é recalculada: dia fechado fica fechado.
- O fechamento lê a verdade (`transactions`, `entries`, `operations` do intervalo do dia) e confere: `zero_sum` (débitos iguais a créditos por asset, `noted` à parte), `entries_match_operations` (o que as entries movem bate com o delta das operations de cada saldo), `version_chain` (versões contíguas, cada `before` igual ao `after` anterior) e `opening_matches_previous_close` (abertura igual ao fechamento anterior do saldo). Qualquer divergência deixa o dia `unbalanced` e grava cada uma em `daily_close_discrepancies`. O dia fecha mesmo assim: a divergência é o relatório, não um erro.
- Grava `daily_closes`, `daily_close_assets`, `daily_close_balances` (um por saldo movido no dia, com abertura, fechamento, débitos, créditos e versões) e `daily_close_discrepancies` (migração `ledger/00009`), e publica na mesma transação os eventos do tópico `kura.daily_close.v1` (`aggregate_id = <ledger_id>:<dia>`).
- O lado de leitura (migração `read/00005`) só mostra um dia quando chegaram o resumo e todas as partes de saldos, em qualquer ordem. `GET /kura/v1/ledgers/{ledger_id}/closes` (`from`/`to` inclusivos, do mais novo para o mais antigo), `GET /kura/v1/ledgers/{ledger_id}/closes/{day}` (404 enquanto o dia não fechou) e `GET .../closes/{day}/balances` (`account_id`, `asset`) são da superfície query.

| Variável | Uso |
|---|---|
| `KURA_CLOSING_INTERVAL` | intervalo entre rodadas de cada tenant, padrão `1m` |
| `KURA_CLOSING_DELAY` | espera depois do fim do dia antes de fechar, padrão `5m`, para o lançamento em voo terminar |
| `KURA_CLOSING_TIMEOUT` | `statement_timeout` de cada dia, padrão `5m` |

Métricas (OTLP), por `db_schema`: `kura_daily_close_lag_seconds` (há quanto tempo o ledger mais atrasado deveria ter fechado o próximo dia; 0 em dia), `kura_daily_close_unbalanced_total` e `kura_closing_last_success_timestamp_seconds`. Alertas em `deploy/observability/prometheus/rules/kura-closing.yaml`:

- `KuraDailyCloseLate` (atraso acima de 1h por 5m): veja no log do `core-kura-closing-worker` o `daily close failed` com `ledger_id`. Timeout num dia muito grande: suba `KURA_CLOSING_TIMEOUT`. Banco fora do ar some sozinho quando ele volta.
- `KuraDailyCloseUnbalanced` (algum dia fechou `unbalanced`): a verdade diverge. Leia `GET .../closes/{day}` ou `daily_close_discrepancies` do dia, e abra incidente com o ledger, o dia e as divergências. Não corrija o dia: ele não é recalculado.
- `KuraClosingStale` (nenhuma rodada sem erro em 10 minutos, ou métrica ausente): o worker parou, não sobe ou não alcança o banco. Confira o pod e o `DATABASE_URL`.

## Tarifas (KUM-25)

Cada rota pode ter um pacote de tarifas por tenant (`PUT /kura/v1/ledgers/{ledger_id}/routes/{route_code}/fees`), versionado como a rota: cada `PUT` publica uma versão nova, `DELETE` publica uma versão `inactive`, e `GET .../fees/versions/{fee_version}` lê uma versão antiga. O módulo é `internal/fees` (layout por módulo do ADR-0004); o ledger fala com ele só por `feesapi.Schedule`. As tabelas `fee_packages` e `fee_usage` ficam no schema do catálogo e são do módulo de tarifas.

- Um lançamento ou commit de hold por rota recebe as pernas de tarifa (`kind = fee`) depois das pernas da rota, na mesma transação. O piso de saldo é checado uma vez no fim: se não houver saldo para principal + tarifa, nada é lançado (`KURA-0001`).
- Cálculo, só com inteiros: a faixa é a última com `from_amount <= amount`; tarifa = `fixed` + `amount * basis_points / 10000` arredondado meio para cima (resto `>= 5000` sobe 1); depois `minimum`/`maximum` (0 = sem limite). Tarifa 0 não gera perna; estouro de int64 é `KURA-0013`.
- Isenções: a conta debitada em `account_ids`, ou o titular dela em `holder_ids`, não paga e não conta uso. `free_per_month = N`: os N primeiros lançamentos por (ledger, rota, conta debitada, mês UTC) não pagam. Só lançamento efetivo conta uso; simulação e `noted` só leem.
- No commit de hold, as pernas de tarifa saem do saldo disponível, não do reservado, e não contam para o limite `KURA-0012`.
- `POST .../fees/simulation` roda o mesmo caminho do lançamento (rota, tarifas, validação, contas) dentro de uma transação que não grava nada, e devolve as pernas que o lançamento teria.
- Pacote que debita ou credita um `account_param` que a última versão da rota não tem é `KURA-0023`; conta ou asset fixo que não existe no ledger é `KURA-0008`/`KURA-0009` como no resto do catálogo.

## Estorno, grupos e lançamento noted

`POST /kura/v1/transactions/{transaction_id}/reversal` (exige `Idempotency-Key`) grava uma transação nova, `type = reversal`, com `reversal_of` apontando para a original. A original não muda no banco (cabeçalho imutável, ADR-0005).

- Sem `legs`, estorna tudo o que ainda resta da original. Com `legs` (pernas da original, com a direção original), estorna só esses valores: estorno parcial. As pernas precisam continuar somando zero por asset (`KURA-0004`) e cada uma precisa existir na original (`KUMI-0001`).
- Limite: o que já foi estornado de cada (conta, asset, balance_key, direção) nunca passa do valor da original (`KURA-0018`). Com tudo estornado, um novo estorno é `KURA-0006`. Só `posting` e `hold_commit` são estornáveis; estornar um estorno ou um `noted` é `KURA-0007`.
- Passa pelo mesmo núcleo do lançamento: contas abertas, ordem de lock, saldo antes/depois e versão por perna, e a mesma checagem de saldo/overdraft (`KURA-0001` se o lado que devolve não tem saldo).
- Concorrência: um advisory lock por (tenant, transação original) serializa os estornos dela, e o que resta é recalculado dentro do lock a partir das entries dos estornos já gravados. Estornos parciais simultâneos nunca passam do original.
- Eventos: `kura.transaction.created.v1` do estorno e `kura.transaction.reversed.v1` da original a cada estorno, com `reversals`, `reversed_amount` por entry, `version = 1 + número de estornos` e `reversed_by` quando fica totalmente estornada. O projetor troca o corpo da original e não reaplica as pernas; o extrato traz `group_id`, `reversal_of`, `reversed_by` e `reversed_amount` por entrada, lidos do corpo da transação projetada.

`group_id` (UUID escolhido pelo cliente) em `POST /kura/v1/transactions` e no commit de hold liga as transações de uma mesma operação de negócio. O servidor só grava e devolve; o estorno herda o grupo da original.

`noted: true` em `POST /kura/v1/transactions` só registra: valida pernas, ledger, assets e contas abertas, grava as entries sem operations, não trava nem muda saldo e não checa overdraft. Responde `type = noted`, com entries sem `balance_before`, `balance_after` e `version`, e publica `kura.transaction.created.v1`. Nunca aparece no extrato nem no saldo; só por id.

## Banco

Modelo no ADR-0005; migrações no ADR-0008. As migrações ficam em [`migrations/`](migrations/README.md), embutidas no binário, e rodam com `core-kura migrate up` (`make migrate`). `core-kura migrate status` (`make migrate-status`) mostra o estado por schema. A API não migra ao subir: no compose isso é o one-shot `core-kura-migrate`, com a mesma imagem. O `migrate up` leva ao fim os tenants de `TENANCY_TENANTS` e também todo tenant que o provisioner marcou no banco (os criados pelo Hashira); ele não consulta o Hashira, então funciona com o Hashira fora do ar e no modo `single`. Execuções simultâneas no mesmo banco (job de deploy e provisioner) se revezam por um advisory lock do goose. Um schema com migrações do Kura sem marca e fora de `TENANCY_TENANTS` (provisionamento que falhou antes da marca) não é migrado: o `migrate up`/`status` registra um WARN `tenant schema is not marked, so it is not migrated` (ADR-0012, emenda do KUM-67).

| Variável | Uso |
|---|---|
| `DATABASE_URL` | para o `migrate`: role que cria schema |
| `DATABASE_MIGRATION_URL` | para o `migrate`: substitui `DATABASE_URL` (no perfil `local`, o dono `kumi` no banco `kura_<usuário>`) |
| `DATABASE_CREATE_IF_MISSING` | `true` cria o banco de `DATABASE_MIGRATION_URL`/`DATABASE_URL` se faltar (só no perfil `local`) |
| `DATABASE_APP_ROLE` | para o `migrate`: role que recebe os `GRANT` (opcional) |
| `DATABASE_JOBS_ROLE` | para o `migrate` e o `provisioner`: role de `KURA_JOBS_DATABASE_URL`, que recebe os mesmos `GRANT` (opcional). Superuser, `BYPASSRLS` ou herdeiro do dono é recusado, como no `DATABASE_APP_ROLE` |
| `TENANCY_MODE` | `shared` (padrão) ou `single` |
| `TENANCY_TENANTS` / `TENANCY_TENANTS_FILE` | `shared`: `<tenant_id>=<schema>,...` ou arquivo yaml |
| `TENANCY_TENANT_ID`, `TENANCY_SCHEMA` | `single` |

Isolamento por tenant (ADR `07`): toda tabela e partição com dado de tenant tem `FORCE ROW LEVEL SECURITY` e a política `tenant_id = NULLIF(current_setting('kumi.tenant_id', true), '')::uuid`. A `kumi-store` faz `set_config('kumi.tenant_id', <tid do token>, true)` (o `SET LOCAL`) no início de cada transação; sem ele, a transação não vê nem grava nada, também numa conexão reaproveitada do pool.

Cada tenant tem um nome base e três schemas: `<base>_catalog`, `<base>_ledger` e `<base>_read` (modelo de leitura, gravado só pelo projetor).

## Registro de tenants do Kanri (KUM-119, ADR 13)

Com `TENANCY_FEED` definido, a API admite o tenant de cada requisição pelo registro em memória da `kumi-tenancy` (`registry`), alimentado pelo Kanri (`kafka`, tópico `kanri.tenant.v1`) ou pelo `tenants.json` do BYOC (`file`). O resolver de `TENANCY_SOURCE` continua dando o schema do tenant até o RLS do ADR 07; o registro decide se o tenant entra. Só a API usa o registro: a projeção consome os eventos de um tenant suspenso, porque eles aconteceram antes da suspensão.

| Resposta | Quando |
|---|---|
| 401 `KUMI-0013` | tenant desconhecido no registro, `provisioning`, `suspended` ou `closed` |
| 403 `KUMI-0003` | o tenant não contratou o `kura` |
| 403 `KUMI-0016` | `usage_blocked` no `kura` |

| Variável | Uso |
|---|---|
| `TENANCY_FEED` | `kafka` ou `file`; vazio deixa o registro desligado (transição, com um `WARN` na partida) |
| `TENANCY_FEED_TOPIC`, `TENANCY_FEED_BROKERS` | tópico (padrão `kanri.tenant.v1`) e brokers (padrão `KAFKA_BROKERS`) |
| `TENANCY_FEED_FILE`, `TENANCY_FEED_RELOAD_EVERY` | arquivo do BYOC e releitura (padrão `60s`) |

O `/readyz` só passa depois de o registro carregar (`tenant-registry`). O tópico precisa existir compactado e com uma partição; sem isso a API não fica pronta, e com a configuração errada ela não sobe. O produto do registro é fixo: `kura`.

## Tenants pelo Hashira (KUM-14)

Com `TENANCY_SOURCE=hashira` (o compose usa), o tenant de cada requisição e de cada evento consumido vem do placement `kura` no Hashira, com cache, revalidação por ETag, eventos de `hashira.tenant.v1` e circuit breaker (ver o README da `kumi-tenancy`). Os tenants de `TENANCY_TENANTS` continuam servidos localmente, sem consultar o Hashira: são os tenants de dev/bootstrap, que o Hashira não conhece. `TENANCY_MODE=single` (BYOC) usa sempre `static`.

| Variável | Uso |
|---|---|
| `TENANCY_SOURCE` | `static` (padrão) ou `hashira` |
| `TENANCY_HASHIRA_URL`, `TENANCY_HASHIRA_TOKEN_URL`, `TENANCY_HASHIRA_CLIENT_ID`, `TENANCY_HASHIRA_CLIENT_SECRET` | consulta ao Hashira com token client credentials (dev: `dev-issuer`; depois, Kagi) |
| `KAFKA_BROKERS` | com `hashira`, obrigatório em todo processo (API inclusive): o cache segue `hashira.tenant.v1` |
| `KURA_PROVISIONER_DATABASE_URL` | worker `provisioner`: role que cria schema (o mesmo do `migrate`) |
| `DATABASE_APP_ROLE` | worker `provisioner`: role que recebe os `GRANT` (padrão `kura_app`) |
| `KURA_TENANT_SCAN_INTERVAL` | relay: a cada quanto procura tenant novo (padrão `5s`) |

Tenant novo, sem restart (ADR-0012):

1. O Hashira publica `hashira.provisioning.requested.v1` em `hashira.provisioning.v1`. O worker `provisioner` (grupo `kura-provisioner`, `libs/kumi-tenancy/go/provisioning`) roda as mesmas migrações do `migrate up` só para o schema do placement (schemas, tabelas, RLS, grants), cria as partições do horizonte e marca o tenant no `<base>_ledger` (`COMMENT ON SCHEMA ... 'kumi.tenant_id=<id>'`). Um schema já marcado por outro tenant é recusado no passo `schema`.
2. Responde `hashira.provisioning.completed.v1` (ou `.failed.v1` com `failed_step` e `error`) direto em `hashira.provisioning.replies.v1`, sem outbox. Pedido repetido responde de novo, igual.
3. Cada deploy leva os tenants marcados à última migração: o `migrate up` do deploy os inclui e, ao subir, o worker `provisioner` roda o mesmo upgrade, para cobrir um tenant que a versão anterior provisionou depois que o job listou os tenants.
4. O relay e o worker de partições percorrem `TENANCY_TENANTS` mais os tenants marcados no banco. O relay procura tenant novo a cada `KURA_TENANT_SCAN_INTERVAL` e abre o laço dele; as partições, a cada execução.

## Lado de leitura (KUM-27)

Módulo `internal/projection`. O projetor consome com o consumer do `kumi-events` (grupo `core-kura-projector`) e grava no `<base>_read` do tenant do evento:

| Tabela | Conteúdo |
|---|---|
| `inbox` | `(consumer, event_id)` aplicados; gravado na mesma transação do efeito (dedup por `ce-id`) |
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
- `min_version` compara com a `version` do saldo (saldos, extrato) ou do recurso (transação, hold, ledger, asset, conta, rota, pacote de tarifas, titular). Abaixo dela, ou recurso ainda não projetado, a resposta é 409 `KUMI-0006` com `Retry-After: 1`. Sem `min_version`, um recurso ainda não projetado responde 404.
- Ler o que acabou de escrever: use o corpo da resposta da escrita ou mande a `version` dela como `min_version` (descrito no contrato, seção *Reading after a write*).
- As listas por id (`ledgers`, `assets`, `accounts`, `holders`, `transactions`, `holds`, `scheduled_transactions`) vêm da mais nova para a mais antiga (ids UUIDv7); `routes` vem por código.
- `?at=` (RFC 3339) em `GET /balances` e `GET /balances/{asset}` responde o saldo naquele instante. O `overdraft_limit` é sempre o atual. O parâmetro entra no contrato por outra sessão; até lá, o extrato com `to` também mostra o saldo histórico (`balance_after` da entrada mais nova).
- `kura_projection_lag_seconds{aggregate_type}`: tempo entre a gravação do evento na outbox (`ce_time`) e a aplicação. Exportado por OTLP para o Prometheus.

### Reprojeção

```bash
core-kura reproject --tenant <tenant_id>
```

Apaga o `<base>_read` do tenant (inbox incluída) e relê os tópicos do começo até o fim que tinham ao iniciar. Pode rodar com o projetor ligado: a limpeza trava as tabelas até terminar, e os dois gravam na mesma inbox, então cada evento é aplicado uma vez. No compose:

```bash
docker compose -f deploy/compose/compose.yaml run --rm core-kura-projector-worker reproject --tenant 01990000-0000-7000-8000-00000000000a
```

**Limite:** os tópicos têm retenção de 7 dias. O comando recusa rodar se algum tópico já perdeu o começo (offset inicial maior que zero), porque reconstruir a partir dele perderia histórico sem aviso. Reprojetar além da retenção pede um snapshot da verdade (`operations` e `transactions`) ou tópicos sem retenção; fica para um card próprio.

## Partições mensais

`transactions`, `entries` e `operations` de cada `<base>_ledger` são particionadas por mês em UTC, com uma partição `DEFAULT` (ADR-0005). A migração inicial cria até 2027-12. Daí em diante, quem cria é o `core-kura partitions ensure`, que roda no worker `KURA_WORKERS=partitions` ao subir e depois a cada `KURA_PARTITION_INTERVAL`.

- Para cada tenant da config (a mesma lista do `migrate`), cria os meses que faltam do mês atual até `KURA_PARTITION_HORIZON_MONTHS` à frente. Toda partição nova recebe RLS ligado e forçado, a política `<partição>_tenant` copiada da tabela-mãe e os mesmos `GRANT`. Rodar de novo não cria nada.
- Cada partição é criada na sua própria transação, com `lock_timeout` de 5s e um advisory lock por tabela-mãe, então dois processos ao mesmo tempo não colidem.
- Criar tabela pede um role dono das tabelas, e o `kura_app` não tem DDL (ADR-0008). Por isso o worker usa `KURA_PARTITIONS_DATABASE_URL` e roda num deployment próprio, não no `outbox-worker`.

| Variável | Uso |
|---|---|
| `KURA_PARTITIONS_DATABASE_URL` | worker `partitions`: role dono das tabelas (o mesmo do `migrate`) |
| `KURA_PARTITION_HORIZON_MONTHS` | meses à frente do atual, padrão 6 (também no comando) |
| `KURA_PARTITION_INTERVAL` | intervalo entre execuções, padrão `24h` |

Na mão, com `DATABASE_URL` apontando para o role do `migrate`: `core-kura partitions ensure`. O comando imprime, por tabela, o horizonte, as linhas na `DEFAULT`, as partições criadas e as bloqueadas.

| Métrica (OTLP) | Alerta ([`deploy/observability/prometheus/rules`](../../deploy/observability/prometheus/rules/kura-partitions.yaml)) |
|---|---|
| `kura_partition_horizon_months{schema,table}`: meses depois do atual cobertos sem buraco; `-1` quando o mês atual não tem partição | `KuraPartitionHorizonShort`: menor que 3 por 1h |
| a mesma, ausente | `KuraPartitionMetricsAbsent`: 30 minutos sem a série, ou seja, worker parado ou sem exportar |
| `kura_partition_last_success_timestamp_seconds`: última execução sem erro | `KuraPartitionMaintenanceStale`: mais de 2 dias (2 × o intervalo padrão) sem sucesso |
| `kura_partition_default_rows{schema,table}`: linhas dos tenants da config na `DEFAULT` | `KuraPartitionDefaultHasRows` (critical): maior que 0 por 10 minutos |

Os testes dos alertas ficam em `deploy/observability/prometheus/tests` e rodam com `make test-alerts` na raiz (promtool via docker).

### Runbook: linhas na `DEFAULT`

Uma linha cai na `DEFAULT` quando chega com um `created_at` de um mês sem partição. Enquanto ela estiver lá, o Postgres recusa criar a partição daquele mês (`23514`): o worker registra a partição como bloqueada, cria os outros meses e mantém o alerta. A saída é tirar as linhas da `DEFAULT`, criar a partição e devolver as linhas.

1. Veja o mês e o tamanho: `SELECT date_trunc('month', created_at AT TIME ZONE 'UTC'), count(*) FROM <base>_ledger.transactions_default GROUP BY 1;` (o mesmo para `entries_default` e `operations_default`). Use um role superuser ou com `BYPASSRLS`, porque o RLS forçado esconde as linhas até do dono da tabela.
2. Pare as escritas daquele tenant (escale o `core-kura-ledger-api` para 0), porque entre os passos 3 e 5 as linhas ficam fora do ledger.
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

Esse roteiro é o mesmo SQL do teste de integração `TestRowsInDefaultBlockTheirMonthUntilMovedOut`. A métrica só conta as linhas dos tenants da config: a linha de um tenant que saiu da config não aparece nela, mas continua bloqueando o mês.

`make migrate-lint` roda o [Squawk](https://github.com/sbdchd/squawk) nas migrações. Na primeira vez, baixa o binário oficial do release do GitHub para `bin/`, conferindo o sha256.

## Build fora do workspace

O repositório compila e testa sozinho, sem o `go.work` e sem a raiz do workspace.

```bash
gh auth setup-git
```

```bash
export GOPRIVATE='github.com/kumi-blocks/*'
```

```bash
make lint test
```

A imagem busca os módulos privados com um token passado como secret do BuildKit:

```bash
GITHUB_TOKEN=$(gh auth token) docker build --secret id=github_token,env=GITHUB_TOKEN --target service -t kumi/core-kura:dev .
```

## Release

Abra um PR da `develop` para a `main` com o título `Release X.Y.Z` (ADR-0028, "Release" no README do `kumi-tools`).

O job `release / version` confere a versão contra o contrato:
- `make api-breaking` contra a última tag `v*`: uma quebra exige major, ou minor enquanto a versão for 0.x;
- mudança em `api/` exige pelo menos minor;
- nenhum `go.mod` pode usar pseudo-versão de lib da `kumi-labs`.

No merge, sem passo manual, a esteira:
- cria a tag `vX.Y.Z` e a release do GitHub;
- marca a imagem `ghcr.io/kumi-blocks/kura` da `develop` com `X.Y.Z`;
- grava a versão em `environments/release/core-kura/image.yaml` no `kumi-gitops`;
- abre no `kumi-api-docs` o PR do contrato do bloco `kura`.

