# Evidências — execução de 20/12/2026 (UTC−03:00)

As duas sessões comparáveis começaram sem cache, processos ou séries anteriores. **Não houve Docker disponível neste host.** A execução real ocorreu por binários nativos (Go 1.25.0, Redis 7.0.15 efêmero, versões/artefatos Jaeger, Collector e Prometheus do Compose), em loopback, com mesmos perfis, seed, configuração lógica e loadgen sem argumentos. O harness está descrito em [reprodução local](reproducao-local.md). As saídas são completas do gerador, não foram copiadas do roteiro ou simuladas. A linha `make reproduce` é o caminho de reexecução no computador com Docker; não afirmamos que se executou esse comando aqui.

## 1. Comparação de carga padrão

- [Antes — relatório textual](before-loadgen.txt): comando `loadgen` (binário construído por `go build -o .../ ./cmd/...` no commit original). Baseline 17:36:01–17:36:20; load 17:36:20–17:36:45. **Legenda:** 120/200 HTTP 200, 80 erros 502 da flaky, p95 8,01 s e 8,1 req/s.
- [Depois — relatório textual](after-loadgen.txt): mesmo comando, versão final, mesma carga. Baseline 17:47:22–17:47:33; load 17:47:33 (52 ms). **Legenda:** 200/200 HTTP 200 (inclui parcial), p95 27 ms, 3.780,3 req/s.
- [Carga suplementar e sondas](after-probe.txt): `loadgen -baseline 0 -requests 90 -concurrency 30 -distinct 90`, depois `python docs/evidencias/sondas.py` (sondas a cada 16 s usando a corretora B e riscos inéditos). 17:47:48–17:49:07. **Legenda:** p95 3,69 s com misses, 90/90 200; primeira sonda flaky falha e reabre; outra fecha, as recotações retornam cache. **Não** é a execução usada na comparação padrão. Os perfis foram os mesmos.

## 2. Testes e compilação

| Comando executado | Artefato | Legenda |
|---|---|---|
| `go clean -testcache; make test` | [make-test.txt](make-test.txt) | Toda a suíte, inclusive a original e os novos testes, verde. |
| `make smoke` | [make-smoke.txt](make-smoke.txt) | Factibilidade original: defaults permitem abertura/recuperação e rajada 49–57. |
| `make vet; make build` | [make-vet-build.txt](make-vet-build.txt) | Análise estática e compilação dos três binários sem erros. |
| `go test -race ./...` | [go-test-race.txt](go-test-race.txt) | Suíte executada com detector de data race; nenhum erro reportado. |

## 3. Jaeger: provas de chamadas omitidas

Com todas as instâncias em execução, usei a API de consulta do Jaeger:
```sh
curl -fsS --get http://127.0.0.1:16686/api/traces \
  --data-urlencode 'service=quotation-api' \
  --data-urlencode 'operation=POST /quotes' \
  --data-urlencode 'limit=300'
```
Janela: sessão iniciada naquele momento (equivalente ao Last Hour, Jaeger novo em cada execução); coleta após 15 s para permitir export. JSON no formato do Jaeger, selecionando um trace inteiro da resposta, sem alterar seus spans; IDs abaixo permitem abrir/baixar o trace enquanto Jaeger ainda estiver de pé. Após reinício só o JSON preservado resta.

| Export | ID do trace/legenda |
|---|---|
| [trace-before.json](trace-before.json) | cf004dc7a02e8ec6c451de87d311ab4f — erro original 502; raiz POST /quotes de 1.694,388 ms, dois spans de saída, sem chamada à terceira seguradora. |
| [trace-breaker.json](trace-breaker.json) | 969c8a23d69e6dc87fe1047ae6f38688 — 4,014 ms, único span de entrada, evento breaker.short_circuit para partner-flaky; slow e degrading em cache; nenhum span HTTP de saída. |
| [trace-cache.json](trace-cache.json) | 52345b5c8820e7249b5d0fa48c2c5b48 — 1,121 ms, três eventos cache.hit (um por parceiro), único span de entrada, sem spans externos. |

## 4. Prometheus: estado e transições

Consultas, copiadas de `query_range`, passo de 5 s; janela de sessão **17:47:22–17:49:22** (carga padrão seguida do suplemento e sondas).
```promql
sum by(partner) (quotation_breaker_state)
```
[Dados de estado](after-breaker-state.json), [gráfico](after-breaker-state.png). Legenda: closed=0, open=1, half_open=2; flaky abre na carga padrão; degrading abre na carga de misses; voltam a closed. Gauge é amostrado; half_open pode durar menos que 5 s (exportação SDK a cada 10 s).
```promql
sum by(partner,from,to) (quotation_breaker_transitions_total)
```
[Dados de transições](after-breaker-transitions.json), [gráfico de arestas](after-breaker-transitions.png). Legenda: os contadores registram **closed→open, open→half_open, half_open→closed** em ambas as parceiras; flaky fez 3 sondas, 2 reaberturas, 1 fechamento; degrading 1 sonda e fechamento. Cada ponto é a primeira amostra ou variação do contador, com valor acumulado; não se inventou a duração do half-open. [Estado](after-breaker-state-default.json) e [transições](after-breaker-transitions-default.json) capturados antes do suplemento (17:47:22–17:47:48): prova da abertura flaky na carga padrão.

![Estado do breaker](after-breaker-state.png)

![Transições observadas](after-breaker-transitions.png)

## 5. Hit rate

```promql
sum(quotation_cache_lookups_total{result="hit"}) / sum(quotation_cache_lookups_total)
```
[Dados](after-hit-rate.json), [gráfico](after-hit-rate.png); janela de sessão fresca **17:47:22–17:47:48**, 5 s de passo. Contadores acumulados desde boot por se tratar de uma única sessão muito curta, antes do suplemento. **Legenda:** first sample 38,46% e final 90,95% (573/630 lookups); a curva sobe com os cinco riscos aquecidos, alguns misses ainda curtos-circuitados. Este número é da carga, não uma projeção de produção. Para tráfego contínuo a consulta recomendada no SAD usa `rate(...[5m])`.

![Hit rate](after-hit-rate.png)

## 6. P95 do POST /quotes — mesma consulta e escala vertical

```promql
histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{http_request_method="POST",service_name="quotation-api"}[5m])))
```
Janela de rate **[5m]** e passo de 5 s, desde boot até export após fase de carga, sem suplemento.
- [Antes — dados](before-p95.json), [gráfico](before-p95.png), janela 17:36:01–17:37:00. **Legenda:** p95 OTel estimado sobe de ~2,425 s a ~9,665 s durante a carga. O relatório do cliente mede p95 real 8,01 s (não confundir com interpolação do histograma).
- [Depois — dados](after-p95.json), [gráfico](after-p95.png), janela 17:47:22–17:47:48. **Legenda:** p95 OTel estimado ~0,024 s, uma amostra finita por causa da duração extremamente curta da carga e da periodicidade de 10 s do SDK; NaN e pontos ausentes não foram preenchidos. Relatório do cliente p95 27 ms.

![p95 antes](before-p95.png)

![p95 depois](after-p95.png)

## 7. Latência de integração

```promql
histogram_quantile(0.95,sum by (partner,le) (rate(quotation_partner_duration_seconds_bucket[5m])))
```
[Dados](after-partner-latency.json), [gráfico](after-partner-latency.png); janela 17:47:22–17:49:22, rate [5m], passo 5 s. **Legenda:** ao final p95 estimados: degrading ~2,08 s (bucket em torno do timeout), flaky ~0,28 s e slow ~1,69 s. Métrica conta apenas consultas HTTP reais, incluindo erros. Não interpreta latência do cache como latência da parceira.

## Repetição com Docker Compose v2

A partir do fork:
1. `git worktree add --detach ../prumo-antes upstream/main` (use o commit upstream original preservado, não o HEAD alterado). Na worktree original, `make down && make reproduce`; salve saída textual. Capture o p95 e trace original durante execução.
2. `make down` na original, retorne ao diretório do fork main e execute `make down && make reproduce`. Salve a saída. Capture p95/hit rate e traces antes de qualquer carga complementar.
3. Rode a carga de misses e o script de sondas; capture estado/transições/latência enquanto Jaeger e Prometheus estão ativos. As métricas são agregadas por scrape; espere uma exportação de ~10 s após carga curta. Não altere perfis.
4. No Prometheus use a aba Graph, intervalos reais e as consultas acima, ou exporte sem perder informação:

```sh
# Defina INICIO/FIM como Unix segundos do intervalo real e QUERY com a expressão acima.
curl -fsS --get http://127.0.0.1:9090/api/v1/query_range \
  --data-urlencode "query=$QUERY" --data-urlencode "start=$INICIO" \
  --data-urlencode "end=$FIM" --data-urlencode 'step=5'
```
Esta foi a forma de captura utilizada. Cada JSON de métrica versionado contém query, start_unix, end_unix, step_seconds e resposta integral; `python docs/evidencias/gerar_graficos.py` (matplotlib) regenera os PNGs a partir dos dados coletados. Não é dependência da PoC.
