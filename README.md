# Prumo Cota — desafio de Fundamentos de Arquitetura de Solução

Entrega do [enunciado](docs/enunciado.md): [SAD — decisões, C4, operação, DR e TCO](docs/sad.md) e [evidências registradas](docs/evidencias/README.md).

O agregador segue consultando as três seguradoras independentes, em série, mas usa Redis como cache-aside por seguradora e corretora, antes de consultar o circuito. O cliente limita uma chamada a 2 s e abre o circuito da seguradora após três falhas em dez segundos; após 15 s admite uma sonda. Sem oferta de uma seguradora, retorna as demais ordenadas, com ausências explícitas; sem nenhuma oferta, recusa explícita. Nenhum prêmio é calculado pela plataforma. O preço dessa escolha é eventual perda de completude, IO/cache efêmero e custo operacional. A conta e os riscos estão no SAD.

## Executar

Pré-requisitos: Docker Compose v2 e Go 1.25 (para comandos de teste locais). Na raiz:

```sh
make test
make smoke
make down && make reproduce
make ps
```

Sem Make: `go test ./...`, `go test ./cmd/partner-mock -run Feasibility -v`, `docker compose down -v`, `docker compose up -d --build --wait`, `docker compose run --rm --build loadgen`. API em localhost:8080, Jaeger em localhost:16686 e Prometheus em localhost:9090. O loadgen original usa 10 baseline sequenciais + 200 requisições com 50 simultâneas, cinco riscos e a corretora A. Leia [como reproduzir as evidências](docs/evidencias/README.md) antes de derrubar o ambiente; `make down` apaga as séries e traces. Para explorar misses e recovery sem adulterar defaults das parceiras: `make load ARGS="-baseline 0 -requests 90 -concurrency 30 -distinct 90"` e sondas após cooldown, conforme evidências.

**Limitação do ambiente de medição:** Docker/Compose não estavam disponíveis no host utilizado. Compilei e executei o código original antes de alterar arquivos, e a implementação final depois, com Go 1.25.0, três processos do mock com exatamente os perfis do Compose, Redis 7.0.15 efêmero, Collector da imagem 0.116.1, Jaeger 1.65.0 e Prometheus 3.1.0. Somente endereços internos foram adaptados para loopback/portas locais; nenhuma lógica dos mocks/loadgen foi alterada. Os relatórios são saídas reais do mesmo binário loadgen, sem argumentos, não saídas fictícias de `make reproduce`. O Compose foi atualizado, porém a execução sob Docker precisa ser confirmada no computador de entrega. As capturas PromQL foram feitas com os serviços ainda vivos. O README explica como repetir com Compose; **não** misture execuções antes/depois de cargas distintas.

| Carga padrão (fase de 200) | Antes | Depois |
|---|---:|---:|
| p95 (cliente) | 8,01 s | 27 ms |
| Sucesso HTTP 200 | 60% | 100% |
| Vazão | 8,1 req/s | 3.780,3 req/s |

O hit rate medido foi 90,95% dos lookups; a carga de cinco riscos quentes não representa produção. A receita/economia não usam esse percentual. Em misses suplementares (90 riscos, 30 simultâneos) medimos p95 3,69 s, não 27 ms. HTTP 200 pode ser parcial.

## Contrato de cotação

```sh
curl -s http://localhost:8080/quotes \
  -H 'Content-Type: application/json' \
  -H 'X-Tenant-Id: corretora-a' \
  -d '{"driver":{"document":"12345678901","birth_year":1985},"vehicle":{"plate":"ABC1D23","model":"Onix 1.0","year":2020,"value_cents":7500000},"coverage":"comprehensive"}'
```

- 200: `tenant_id`, `quotes` em ordem crescente como antes, `elapsed_ms`, `degraded` booleano, `missing_partners` (lista de objetos `partner` e `reason`: circuit_open, timeout, unavailable). Cada proposta preserva quote_id, premium_cents, currency e coverage_cents; `source` = partner/cache; `obtained_at` (UTC, início da consulta à origem, aproximação conservadora), `age_seconds`, `valid_for_seconds` restante ao apresentar. O cabeçalho X-Tenant-Id é ecoado. Cache válido completo não é degradado por si só.
- 502 sem nenhuma oferta: `{"error":"no partner quote available","degraded":true,"missing_partners":[...],"action":"try again later"}`. Não há retry automático. 400/403 existentes e GET /healthz permanecem.
- Repetir corpo normalizado com corretora A aquece cache; trocar para corretora B exige novas propostas. Chave literal: `prumo:quote:v1:<base64url(tenant_id)>:<base64url(partner_name)>:<sha256(JSON(Request normalizado)) em hexadecimal>`. Inclui todos os campos do risco (CPF, ano de nascimento, placa, modelo, ano, valor, cobertura) no digest; nenhum CPF ou placa em texto aberto na chave. Digest é pseudonimização. TTL não deslizante = min(300 s configuráveis, validade do parceiro, 24 h), contando do início da consulta. Vencida não é servida, nem com breaker aberto. Alteração de qualquer campo gera outra chave; TTL é a única invalidação automática. Redis indisponível vira miss e cliente protegido é usado.

Configuração em `internal/platform/config.go` e `docker-compose.yml`:

| Variável | Default | Função |
|---|---:|---|
| REDIS_ADDR | localhost:6379 (redis:6379 no Compose) | Endereço Redis |
| REDIS_TIMEOUT_MS | 100 | Prazo de IO e pool para operação de cache |
| CACHE_TTL_SECONDS | 300 | Limite local, máximo 86400 |
| PARTNER_TIMEOUT_MS | 2000 | Timeout HTTP completo por parceiro |
| BREAKER_FAILURE_THRESHOLD | 3 | Falhas na janela móvel |
| BREAKER_WINDOW_SECONDS | 10 | Janela móvel |
| BREAKER_OPEN_SECONDS | 15 | Cooldown antes de uma única sonda |

## Telemetria e evidências

| Métrica OTel | Prometheus | Atributos |
|---|---|---|
| quotation_breaker_state | quotation_breaker_state | partner; valores 0/1/2 (closed/open/half_open) |
| quotation_breaker_transitions | quotation_breaker_transitions_total | partner, from, to |
| quotation_cache_lookups | quotation_cache_lookups_total | partner, result=hit/miss |
| quotation_partner_duration (s) | quotation_partner_duration_seconds_bucket/_count/_sum | partner, outcome=success/error |

Eventos no span de POST /quotes: cache.hit (partner, age_seconds), breaker.short_circuit (partner), cache.unavailable (partner). Sem CPF, placa, quote_id ou conteúdo do corpo nos atributos. As consultas, janelas, arquivos exportados do Jaeger, gráficos e saídas dos testes estão em [docs/evidencias](docs/evidencias/README.md).

## Escopo e próximos passos

Implementado: breaker por parceira com relógio injetável e máquina de estado Go, timeout, cache Redis usando go-redis/v9, fallback parcial/refusal, métricas e eventos, testes e medições. Boot usa `NewResilientService`; `NewService` preserva a composição legada apenas para consumidores/testes originais contraditórios com o novo comportamento; não há uso dela na API e o cache indisponível não desativa a solução. Os testes originais continuam sem alterações.

Proposta, não implementada: persistência auditável, hospedagem e DR no Brasil, autenticação/segregação operacional, WORM e gestão de chaves, alertas operacionais. Com mais tempo validaria com Compose v2, tráfego real e SLO de completude, afinaria a estratégia de abertura por parceiro e orçamento de cache, validaria resposta e auditoria com produto e encarregado. Não implementei paralelização opcional, retry, rate limiting, bulkhead ou coordenação entre réplicas. Consulte o SAD para quatro limites explícitos, segurança e risco financeiro.
