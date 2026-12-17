# Migrações do Kura

[goose](https://github.com/pressly/goose), SQL versionado e embutido no binário (`embed.go`). Lint com [Squawk](https://github.com/sbdchd/squawk). A regra completa está no ADR-0005 e a escolha das ferramentas no ADR-0008.

Com `<base>` = `DATABASE_SCHEMA` (padrão `kura`), `catalog/` vai para o schema `<base>_catalog`, `ledger/` para `<base>_ledger` e `read/` (modelo de leitura, KUM-27) para `<base>_read`, nessa ordem. Cada schema tem a sua `goose_db_version`.

## Expand/contract

Nenhuma migração pode quebrar a versão anterior do binário.

- **Expand** só adiciona e passa no Squawk sem exceção.
- **Contract** remove o antigo numa versão posterior. É o único lugar onde uma regra destrutiva do Squawk pode ser ignorada, e a justificativa fica no próprio arquivo, numa linha `-- reason:` logo acima do ignore:

```sql
-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- reason: contract of 00003_account_display_name; no running binary, nor the rollback one, reads accounts.name
-- squawk-ignore ban-drop-column
ALTER TABLE accounts DROP COLUMN name;
```

O Squawk não aceita texto depois do nome da regra, e o ignore vale só para a linha seguinte (numa `CREATE TABLE`, fica acima da coluna). O `make migrate-lint` reprova `squawk-ignore` sem `-- reason:` logo acima.

## Criar uma migração

1. Adicione `NNNNN_nome.sql` em `catalog/` ou `ledger/`, com o próximo número da pasta e sem nome de tenant. Comece com `-- +goose Up` e os dois `SET LOCAL` de timeout. Bloco `DO $$` vai entre `-- +goose StatementBegin` e `-- +goose StatementEnd`. Não escreva `Down`: o rollback é o binário anterior.
2. No `ledger/`, para referenciar o catálogo, use o `set_config` de `search_path` da migração inicial.
3. Tabela nova precisa de `tenant_id`, `ENABLE` e `FORCE ROW LEVEL SECURITY` e da política `USING (tenant_id = NULLIF(current_setting('kumi.tenant_id', true), '')::uuid)` com o mesmo `WITH CHECK`. Sem o `NULLIF`, uma conexão do pool que já teve tenant dá erro de cast em vez de não ver nada; o teste de integração recusa outra forma.
4. `make migrate-lint test-integration`

## Índice em tabela particionada

`transactions`, `entries` e `operations` são particionadas, e o Postgres não aceita `CREATE INDEX CONCURRENTLY` na tabela pai. Índice novo nelas é uma migração Go em `go_migrations.go`, com o próximo número da pasta do grupo e um `migrate.PartitionedIndex`: ele cria o índice da pai com `ON ONLY`, o de cada partição com `CONCURRENTLY` e anexa um a um, sem bloquear escrita. Se falhar, o próximo `migrate up` continua de onde parou. Remover um índice delas é contract em SQL, com `lock_timeout`. A decisão está no ADR-11 do repositório architecture.

`testdata/` guarda os casos que o `make migrate-lint` confere a cada execução. Não é aplicado.

## Aplicar

```bash
DATABASE_URL='postgres://...' DATABASE_APP_ROLE=kura_app DATABASE_SCHEMA=kura go run ./cmd/core-kura migrate up
```

`migrate status` lista cada migração por schema, com o estado e a data de aplicação.
