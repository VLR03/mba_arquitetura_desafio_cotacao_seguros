# SAD — Prumo Cota: fronteira resiliente de cotação

**Decisão:** proteger cada integração de forma independente, reaproveitar somente propostas válidas da mesma corretora e entregar o conjunto disponível. A plataforma não precifica. A solução deve reduzir compra de consultas sem comprometer a rastreabilidade prevista no cenário. Este documento distingue a PoC local da proposta de produção; referências regulatórias são as premissas do [enunciado](enunciado.md), não um parecer jurídico.

## 1. Introdução

**Destinatários:** CTO (margem, investimento e SLA), operação (diagnóstico e recuperação) e encarregado/auditoria (segregação, descarte e origem do prêmio). Escopo: POST /quotes, validação do inquilino, agregação e fronteira HTTP com três seguradoras, Redis e evidência OpenTelemetry. Excluídos: motor de preço, emissão de apólice, CRM, autenticação, cobrança, persistência real de auditoria, retry, bulkhead, rate limiting, fila e Kubernetes.

Restrições do cenário: Go 1.25, Compose v2, Redis, OTel/Jaeger/Prometheus, perfis dos mocks imutáveis, R$ 0,04 por consulta, três consultas/cotação, 120 mil cotações/dia útil, 22 dias/mês, receita R$ 0,25 por apresentação. Honorabilidade de até 24 h, validade técnica padrão de 300 s, retenção de auditoria imutável de cinco anos, Prumo operadora e cada corretora controladora. Não confundir retenção de auditoria com retenção de cache. Decisões negociáveis: TTL, breaker e retorno parcial (§4), hospedagem (§5) e orçamento (§8).

| Pressuposto (não medido em produção) | Origem e valor | Consequência se falso |
|---|---|---|
| Recotação dentro da validade | Hipótese comercial conservadora: 15% dos pares risco/seguradora consultados poderiam reaproveitar resultado de mesma corretora em 5 min (base); 30% otimista. São acertos efetivos, já descontadas falhas, chaves alteradas e cache frio. | A economia cai proporcionalmente; se abaixo do ponto de equilíbrio §8, reavaliar TTL com produto, sem extrapolar validade. |
| Validade | 300 s na resposta nominal de cada mock; 24 h teto comercial do cenário. | Parceira que reduzir validade reduz TTL efetivo/hit rate, nunca estende validade local. |
| Distribuição de uso | 120.000 apresentações/dia em 10 h úteis, aproximadamente 3,33 cotações/s em média, picos de 50 simultâneas como teste, não como previsão. | Dimensionamento e custo §8 mudam; teste mais largo necessário antes de produção. |
| Auditoria | 2 KiB por apresentação incluindo até três referências de origem, metadados, integridade; duas cópias; 100% das apresentações conservadas 60 meses. Estimativa de engenharia. | Medir tamanho real e revisar orçamento e capacidade §7/8; jamais reduzir retenção para economizar. |
| Receita | R$ 0,25 por apresentação HTTP 200, inclusive parcial se aceita pelo comercial; 120 mil apresentações/dia. | Se parciais não forem cobradas ou demanda cair, margem projetada diminui. Medir conversão e disponibilidade separadamente. |

## 2. Visão geral

C4 nível 1 (contexto, atores e sistemas; lógica da Prumo antes/depois sem mudança de responsabilidade):

```mermaid
flowchart LR
  B(["Corretor<br/>Pessoa"])
  C(["CTO / operação / encarregado<br/>Pessoas"])
  S["Prumo Cota<br/>Sistema intermediador"]
  P1["Seguradora lenta<br/>Sistema externo"]
  P2["Seguradora instável<br/>Sistema externo"]
  P3["Seguradora degradante<br/>Sistema externo"]
  B -->|"Risco + corretora; HTTP JSON, X-Tenant-Id"| S
  S -->|"Propostas de prêmio e origem; HTTP JSON"| B
  S -->|"Consulta de prêmio; HTTP JSON"| P1
  S -->|"Consulta de prêmio; HTTP JSON"| P2
  S -->|"Consulta de prêmio; HTTP JSON"| P3
  C -->|"Diagnóstico; HTTP UI Jaeger/Prometheus"| S
```

C4 nível 2 — **antes** (configuração original do Docker Compose, sem cache conectado):

```mermaid
flowchart LR
  B(["Corretor<br/>Pessoa"])
  subgraph PR["Prumo Cota — contêineres"]
    A["quotation-api<br/>Go"]
    R[("redis<br/>Redis; sem ligação")]
    O["otel-collector<br/>OTel"]
    J["jaeger<br/>Traces"]
    M["prometheus<br/>Métricas"]
  end
  S["partner-slow<br/>Contêiner externo simulado"]
  F["partner-flaky<br/>Contêiner externo simulado"]
  D["partner-degrading<br/>Contêiner externo simulado"]
  B -->|"Cotação; HTTP JSON + tenant"| A
  A -->|"1: consulta; HTTP JSON sem timeout"| S
  A -->|"2: consulta; HTTP JSON sem timeout"| F
  A -->|"3: consulta; HTTP JSON sem timeout"| D
  A -->|"Traces e métricas; OTLP gRPC"| O
  O -->|"Traces; OTLP gRPC"| J
  M -->|"Scrape métricas; HTTP :8889"| O
```

C4 nível 2 — **depois**:

```mermaid
flowchart LR
  B(["Corretor<br/>Pessoa"])
  subgraph PR["Prumo Cota — contêineres"]
    A["quotation-api<br/>Go; proteção por parceira"]
    R[("redis<br/>Cache efêmero")]
    O["otel-collector<br/>OTel"]
    J["jaeger<br/>Traces"]
    M["prometheus<br/>Métricas"]
  end
  S["partner-slow<br/>Contêiner externo simulado"]
  F["partner-flaky<br/>Contêiner externo simulado"]
  D["partner-degrading<br/>Contêiner externo simulado"]
  B -->|"Cotação; HTTP JSON + tenant"| A
  A -->|"200 completo/parcial ou 502 explícito; HTTP JSON"| B
  A -->|"Propostas com TTL e origem; RESP/TCP"| R
  A -->|"Consulta em miss e circuito permitido; HTTP JSON 2s"| S
  A -->|"Consulta em miss e circuito permitido; HTTP JSON 2s"| F
  A -->|"Consulta em miss e circuito permitido; HTTP JSON 2s"| D
  A -->|"Traces + métricas de negócio; OTLP gRPC"| O
  O -->|"Traces; OTLP gRPC"| J
  M -->|"Scrape métricas; HTTP :8889"| O
```

Delta: conecta Redis na agregação; acrescenta breaker por parceira à fronteira de saída, timeout, retorno parcial e sinais OTel de domínio; mantém sequência e ordenação, mocks, destinos de telemetria e loadgen. Remove o aborto antecipado na composição de produção da API. O Redis não recebe o corpo original do risco, só uma chave pseudonimizada e proposta com origem. Benefício ao corretor: resposta utilizável mesmo com indisponibilidade de fornecedor; ao CTO: evita adquirir consultas repetidas; à operação: distingue espera externa de bloqueio e hit; ao encarregado: origem preservada e segregação por chave.

## 3. Requisitos testáveis

| ID | Requisito funcional | Verificação / escopo |
|---|---|---|
| RF-01 | POST /quotes requer corretora cadastrada em X-Tenant-Id; ausente 400, desconhecida 403. | Testes de handler existentes. |
| RF-02 | Requisição inválida é rejeitada 400; cobertura default comprehensive, terceira parte aceita. | Testes de request e handler. |
| RF-03 | Resposta 200 lista apenas propostas obtidas de parceira/cache, ordenadas por prêmio crescente e ecoa tenant. | Testes de agregação/handler. |
| RF-04 | Em toda apresentação, registrar quem, quando, fornecedor, prêmio, origem e validade, imutavelmente por 5 anos. | Proposta de auditoria §5/7/8; PoC devolve campos de origem. Teste de produção: recuperar registro e verificar integridade. |
| RF-05 | Cada consulta válida pode ser reutilizada só para tenant, parceiro e risco idênticos antes do vencimento. | Testes de isolamento, expiração e fluxo de hit §5. |
| RF-06 | Um parceiro indisponível não impede as outras propostas; a resposta lista ausências e sinaliza degradação; sem proposta responde 502 com erro explícito. | Testes de fallback e contrato. |
| RF-07 | Circuito aberto não faz HTTP para parceiro; somente uma sonda após espera; fecha em sucesso ou reabre em falha. | Testes do cliente e séries/traces §6. |
| RF-08 | GET /healthz indica saúde do processo, não saúde dos fornecedores. | Teste existente; saúde das integrações via métricas. |

| ID | Não funcional | Métrica / hoje | Alvo e unidade | Método | Origem |
|---|---|---|---|---|---|
| RNF-01 | Tempo percebido | p95 sob carga: 8,01 s | ≤ 4 s no perfil padrão | loadgen padrão (todas as respostas); aproximação PromQL §6 | Timeout 2 s por parceiro, cache quente evita lenta; tolerância comercial proposta de 4 s. Frio pode exceder; não é garantia absoluta. |
| RNF-02 | Disponibilidade útil | % HTTP 200 sob carga: 60% (120 de 200) | ≥ 95% na carga padrão (inclui parcial) | loadgen, status 200 / concluídas × 100 | Propostas de pelo menos uma seguradora têm valor; não confundir com completude. |
| RNF-03 | Vazão | req/s carga: 8,1 req/s | ≥ 25 req/s na carga padrão | loadgen (concluídas / duração fase) | 50 em voo, demanda média de 3,33/s; cache deve permitir margem para pico; alvo experimental. |
| RNF-04 | Limite por chamada externa | sem timeout no cliente original | 2 s por consulta (inclui corpo) | timeout do cliente, teste e histograma por parceiro | Lenta até 1,7 s + 0,3 s de margem; degeneração até 6 s não pode ser esperada integralmente. |
| RNF-05 | Isolamento e validade | sem cache | 0 reutilizações entre tenants; TTL ≤ 300 s e ≤ validade de origem | testes com tenants/risco/relógio; inspeção TTL Redis | Contrato de segregação e validade técnica/comercial. |
| RNF-06 | Custo de aquisição | 7,92 milhões consultas/mês nominal (não medição de carga) | ≥ 15% de hit rate efetivo de produção (hipótese §1) | PromQL §6, validar perfil por janela útil e contabilidade da parceira | Economia mensal de R$ 47.520 no cenário base §8. |
| RNF-07 | Rastreabilidade | sem auditoria persistente | 100% apresentações retidas por 60 meses; RPO 0 confirmadas | conferência de recibos e testes de restauração (proposta) | Premissa regulatória do enunciado. |

## 4. Detalhamento — decisões da fatia PoC

### D1 — Circuit breaker e timeout (RF-07, RNF-04)

**Contexto:** flaky falha 40%, inclusive rajada de nove falhas determinísticas; degrading acrescenta 300 ms acima de cinco simultâneas, até 6 s; slow leva 1,3–1,7 s. A base espera sem timeout. **Opções:** circuito global (uma falha compromete fornecedores independentes), por par (tenant, parceiro) (cada tenant precisaria reaprender falhas externas), breaker por parceiro. Biblioteca externa (ex. gobreaker, opção não adotada) reduziria manutenção, mas suas políticas de contagem/tempo precisariam de adaptação para janela móvel e instrumentação; aqui um pequeno autômato com mutex, relógio injetável e teste explícito expõe as transições sem dependência adicional. **Escolha:** instância por nome de parceiro, por processo. Closed permite chamadas; 3 falhas de integração concluídas em janela móvel de 10 s abrem, mesmo intercaladas com sucessos; não é uma taxa. Falhas de transporte, timeout do cliente, HTTP não-200 ou corpo ilegível contam; cancelamento do contexto do chamador não é falha da parceira. Erros de marshaling/URL local não contam. Janela cobre cerca de cinco chamadas sequenciais à lenta e as rajadas de 503/timeout sob concorrência; 3 limita custo de aprendizado de falha a R$ 0,12 em sequência (in-flight pode exceder), sem abrir no primeiro ruído. 10 s mantém memória curta. Timeout de 2 s preserva slow e transforma lentidão em falha; não há retry.

Open recusa sem criar requisição HTTP por 15 s (tempo superior ao teto de degradação de 6 s, permitindo drenagem); requisições após esse prazo e sem cache válido competem por uma única sonda half-open. Uma sonda é suficiente para validar alcance evitando nova rajada; sucesso fecha e limpa histórico, falha reabre por 15 s; cancelamento da sonda reabre conservadoramente. Resultados atrasados de permissões da geração anterior não alteram o estado, para que um sucesso antigo não feche um circuito recém-aberto. Estado muda de forma preguiçosa na próxima consulta, não por timer; gauge mostra estado efetivo, contador registra transições inclusive rápidas. Consequência ruim: falso positivo em taxa normal de 40% sob carga, perda temporária de oferta, volume comprado não limitado antes de abrir, estado local; ganho é proteger espera e custo, não maximizar completude.

### D2 — Cache por parceira (RF-05, RNF-05/06)

**Contexto:** toda chamada custa R$ 0,04; mesma placa não implica mesmo risco ou mesmo prêmio negociado. **Opções:** cache agregado (só funciona bem se todas as propostas estão presentes/válidas, exige invalidar conjunto inteiro); cache por parceiro (reaproveita propostas independentes, maior cardinalidade/IO). **Escolha:** cache-aside por parceiro em Redis; antes do breaker, procurar proposta de mesma corretora e risco normalizado. Chave literal:

`prumo:quote:v1:<base64url(tenant_id)>:<base64url(partner_name)>:<sha256(JSON(Request normalizado)) em hexadecimal>`

Request contém documento, ano de nascimento, placa, modelo, ano, valor em centavos e cobertura, sem omitir fator de risco. Normalize preserva a semântica da base (trim, uppercase placa, cobertura default); serialização de struct é estável. Tenant mantém case e não contém delimitador codificado. Digest não é anonimização; produção necessita HMAC com segredo gerenciado, ACL e criptografia (proposta), sem acesso direto de corretoras ao Redis. Quote inclui ID original, parceiro, prêmio, moeda e cobertura, instante e validade. TTL = menor entre `CACHE_TTL_SECONDS=300`, `valid_for_seconds` da origem e teto de 24 h; validade conservadora a partir do início da consulta. Expiração não deslizante, resposta de hit traz idade, instante de origem e validade restante; não prolonga vencimento, mesmo em circuito aberto. Se TTL restante <1 s, tratar como miss; nunca usar vencida. Alteração de qualquer campo muda chave; nenhum mecanismo de invalidação antecipada por alteração de tarifa (limite). Mudar versão de prefixo torna entradas inacessíveis e antigas expiram em até 300 s com defaults. Cache indisponível/corrompido vira miss e segue para breaker; prazo de operação Redis 100 ms (objetivo <5% do timeout externo); sem retry. Não armazenar erros ou recusas. Descarte físico via TTL e instância efêmera sem AOF/RDB; em produção, demanda de descarte dirigida exige procedimento de purga tenant antes do TTL se necessário. Consequências: consultas simultâneas ainda podem adquirir duas propostas (sem singleflight e sem atomicidade entre consulta/cache); perda do Redis aumenta custo e concorrência (§7). Não utilizar hit rate sintético na conta §8.

### D3 — Fallback parcial (RF-03/04/06)

**Contexto:** API original aborta com 502 quando qualquer parceiro falha, descartando propostas já obtidas. **Opções:** cache vencido (risco de prêmio não honrado, descartado), recusa de qualquer conjunto incompleto (mantém problema comercial) ou retorno parcial. **Escolha:** tentar cada parceiro serialmente na ordem configurada, primeiro cache, depois cliente protegido. HTTP 200 se ao menos uma proposta; `degraded=true` se houver parceiro ausente, `missing_partners` com nome e motivo estável (circuit_open, timeout ou unavailable); ordenação crescente continua. Cada proposta contém `source` (partner/cache), `obtained_at` e `age_seconds`; mantém quote_id e prêmio de origem. Cache válido com todas as três propostas é completo, mas origem de cache sempre visível. Sem propostas, 502 com `error="no partner quote available"`, `degraded=true`, lista das ausências, e ação de tentar novamente mais tarde, não retry automático. Validação 400/403 atual permanece. A auditoria de toda apresentação (incluindo cache e parcial) é proposta §5; não há persistência na PoC. Consequências: corretora pode não ver menor preço do mercado; UI futura deve avisar quais faltaram; sucesso HTTP não mede completude; serial frio pode chegar a ~6,6 s (3 × 2 s + até 6 × 100 ms Redis), bônus paralelo deixado de fora para manter testes e limitar escopo.

C4 nível 3 — componentes da **quotation-api**:

```mermaid
flowchart LR
  B(["Corretor<br/>Pessoa"])
  subgraph API["quotation-api — contêiner Go"]
    H["HTTP API<br/>handler.go; valida e normaliza"]
    S["Agregador<br/>service.go"]
    C["Cache-aside<br/>cache.go; chave e TTL"]
    P["Cliente parceiro<br/>client.go; HTTP timeout"]
    K["Breaker por parceiro<br/>breaker.go; autômato"]
    M["Instrumentação<br/>OTel SDK"]
  end
  R[("redis<br/>Contêiner")]
  X["Três parceiros<br/>Contêineres externos"]
  O["otel-collector<br/>Contêiner"]
  B -->|"HTTP JSON + tenant"| H
  H -->|"Request normalizado + tenant; Go"| S
  S -->|"Lookup/store proposta; Go"| C
  C -->|"GET/SET com TTL; RESP/TCP"| R
  S -->|"Miss: quote; Go"| P
  P -->|"Permissão e desfecho; Go"| K
  P -->|"Somente quando permitido; HTTP JSON"| X
  S -->|"Hits/misses e eventos; OTel API"| M
  P -->|"Latência e curto-circuito; OTel API"| M
  K -->|"Estado e transições; OTel API"| M
  M -->|"Métricas/traces; OTLP gRPC"| O
```

### Limites conscientemente não resolvidos

| Gatilho | Limite | Efeito na corretora |
|---|---|---|
| 50 misses simultâneos | Sem bulkhead, muitas chamadas passam enquanto circuito fechado; breaker não é limite de concorrência. | Timeouts e propostas omitidas antes de abrir. |
| Duas réplicas ou reinício | Circuito local por processo; não compartilha aprendizado. | Uma réplica corta, outra espera; reinício reaprende e compra consultas. |
| Tarifa revogada antes do TTL | TTL único mecanismo automático de invalidação, não há evento de revogação. | Até 5 min de preço anteriormente válido mas comercialmente revogado; exige processo operacional de purga e contrato com parceiros. |
| Uma corretora monopoliza tráfego | Sem rate limiting/fairness ou autenticação real; allowlist não é identidade autenticada. | Outras tenants sofrem saturação/abertura de circuito comum; não há vazamento de cache por isso, mas há risco de disponibilidade. |

A relação com RNFs/RFs está nos testes da §5, alarmes §6, modo degradado §7 e custo §8.

## 5. Implementação e hospedagem

### Mapa do mecanismo para o código e prova

| Requisito | Implementação | Prova / comportamento |
|---|---|---|
| RF-01/02/08 | `internal/quotation/handler.go`, `internal/quotation/request.go`, configuração em `internal/platform/config.go` | Testes existentes preservados: validação, allowlist, healthz. |
| RF-07/RNF-04 | `internal/partner/client.go` (timeout + permissão antes de Do), `internal/partner/breaker.go` (mutex, geração, relógio), `internal/partner/metrics.go` | `internal/partner/breaker_test.go`: 3 falhas, chamadas contadas, circuito independente, janela, única sonda, reabertura/fechamento, rejeição de sucesso atrasado e timeout simulado (sem sleep). O smoke original fixa a viabilidade dos perfis. |
| RF-05/RNF-05 | `internal/quotation/cache.go` (go-redis/v9 v9.17.2, RESP, chave, TTL), `internal/quotation/service.go` (cache-aside, validade e origem) | `internal/quotation/resilient_test.go`: relógio controlado, tenant A/B, risco alterado, validade curta, Redis indisponível simulado e hit antes do circuito. Integração Redis real na carga medida. |
| RF-03/06 | `internal/quotation/service.go`, `internal/quotation/request.go`, `internal/quotation/handler.go` | Testes de agregação original e novos testes HTTP para 200 parcial e 502 sem proposta. |
| RNF-01/02/03/06 | `cmd/quotation-api/main.go`, `docker-compose.yml`, instrumentos acima e SDK intacto em `internal/platform/telemetry.go` | [Relatórios e gráficos](evidencias/README.md) de carga idêntica; consulta de cache e traços por parceiro. |
| RF-04/RNF-07 | PoC preserva identidade, preço, parceiro, instante conservador de origem, validade e fonte no contrato. | **Proposta**: gravar antes de apresentar em armazenamento imutável com redundância síncrona. Não existe banco de auditoria no Compose. |

O boot cria Redis, cliente protegido e `NewResilientService`; configuração de TTL e limiares é validada no boot. `NewService` permanece como composição legada explícita para testes da base que assertam o aborto do comportamento anterior. Não é usada em nenhum boot da API; não há variável para desabilitar fallback ao falhar Redis. A agregação permanece serial. Os mocks e o gerador de carga têm conteúdo idêntico ao commit original. Não há retry de parceiro.

**Resultado da PoC** (medição em processos locais, não Docker, mesmos binários/perfis/carga):

| Fase de loadgen (200 requisições, 50 em voo) | Antes | Depois |
|---|---:|---:|
| P95 cliente (percentil nearest-rank de todas as respostas) | 8,01 s | 27 ms |
| HTTP 200 | 120/200 (60%) | 200/200 (100%) |
| Requisições concluídas por segundo | 8,1 | 3.780,3 |
| P99 cliente | 8,03 s | 30 ms |

Os três alvos experimentais §3 foram alcançados na carga padrão. A fase sequencial aqueceu cinco riscos; 573 hits de 630 tentativas de lookup (90,95%), não 98%, porque a flaky falhou e seu circuito ficou aberto: miss não é automaticamente consulta comprada. Os 50 workers terminaram a carga em apenas 52 ms; esta vazão mede o cenário sintético, **não dimensionamento de produção**. 100% HTTP 200 não significa 100% de conjuntos completos. Experimento suplementar de 90 riscos distintos, 30 simultâneos, sem alterar perfil: 100% 200, p95 3,69 s, 12,9 req/s. Com cache frio, a lenta continua impondo latência e a degradante pode abrir; não prometer p95 de 27 ms para produção. O histograma OTel tem buckets e janela diferentes do relatório cliente; aproximações não são números contraditórios.

### D4 — Hospedagem (proposta de produção, não provisionada)

**Contexto**: dados pessoais e condições de corretoras, origem do prêmio e trilha imutável por cinco anos; operação precisa de isolamento, controle de acesso, restauração e evidência auditável. **Opções**: on-premise em um site único (controle físico, mas disponibilidade regional e equipe/capex pesados); cloud única em região estrangeira (transferência internacional e contratos adicionais sem benefício demonstrado); cloud com processamento/armazenamento primário em domínio de falha no Brasil e réplica em segundo site brasileiro independente. **Escolha**: última opção, com orçamento paramétrico §8; residência nacional é decisão de minimização contratual do cenário, não uma alegação de que a LGPD exige sempre residência no Brasil. Validar localização real de backups, telemetria, suporte e subprocessadores em contrato antes de contratar. Se não houver um segundo domínio no Brasil com RPO/RTO necessários, avaliar segundo provedor/site nacional e revisar custo/latência de confirmação. Não prometer região específica sem contrato.

Desenho de produção proposto: duas réplicas API em redes privadas em zonas independentes, LB TLS, autenticação da corretora e autorização de tenant vinculada à identidade (PoC só allowlist), egress com TLS e identidade de serviço; Redis em rede privada com ACL por aplicação, HMAC de versão para chave, TLS, limite de memória e sem backup de cache pessoal desnecessário. Trace/métricas com RBAC e retenção de 7/30 dias, sem corpo de requisição, CPF, placa e quote_id. Acesso de operação por papéis e trilha de auditoria administrativa. Acesso a dados somente por necessidade; processo de solicitação de titular via controladora.

Auditoria proposta: cada apresentação recebe identificador próprio e recibo de integridade, timestamp UTC, tenant, conjunto apresentado com ID/hash de origem, seguradora, prêmio, validade, origem cache/parceira, motivos de ausência e versão do algoritmo de chave. Registrar somente os dados necessários, referência pseudonimizada de risco se exigida para vinculação autorizada; separar identidade de apresentação, cifrar, gestão de chaves e acesso por função. Append-only/WORM com retenção 60 meses e cópia em site independente; confirmar persistência síncrona de registro antes de entregar 200 para alcançar RPO zero de apresentações confirmadas. Se não for possível registrar, recusar apresentação explicitamente (proposta futura). Verificar hashes/recuperação em amostragem mensal e restaurar em teste trimestral; descarte após 60 meses conforme retenção contratual e exceções legais aprovadas. Impactos ruins: mais custo, latência de confirmação, dependência de serviços e incompatibilidade entre confirmação dupla e disponibilidade se um site falhar; negociação comercial necessária. A PoC não implementa estes controles nem é pronta para produção.

## 6. Operação e gestão de mudanças

Nomes emitidos no code OTel e normalizados pelo exporter Prometheus do Compose:

| Instrumento OTel | Série Prometheus / dimensões | Interpretação |
|---|---|---|
| `quotation_breaker_state` | `quotation_breaker_state{partner}` | 0 closed, 1 open, 2 half_open; por réplica. |
| `quotation_breaker_transitions` | `quotation_breaker_transitions_total{partner,from,to}` | Contador cumulativo por aresta; prova half-open mesmo se sonda terminar entre scrapes. |
| `quotation_cache_lookups` | `quotation_cache_lookups_total{partner,result}` | hit/miss; Redis down também miss; não contabilizar miss curto-circuitado como compra. |
| `quotation_partner_duration` (s) | `quotation_partner_duration_seconds_bucket/count/sum{partner,outcome}` | Apenas chamadas realmente autorizadas; outcome success/error. |
| SDK original HTTP | `http_server_request_duration_seconds_bucket{http_request_method,http_route,http_response_status_code}` | Latência de entrada; sem PII. |

Events no span de entrada: `cache.hit` com partner e age_seconds; `breaker.short_circuit` com partner; adicional `cache.unavailable` com partner para erro Redis. O histograma de latência de domínio usa buckets em segundos 0,025; 0,05; 0,1; 0,15; 0,2; 0,3; 0,5; 0,8; 1; 1,3; 1,5; 1,7; 1,8; 2; 2,1; 3; 6 (detalham o perfil rápido de 80–200 ms, o lento de 1,3–1,7 s e o timeout de 2 s, com margem de escalonamento). A ausência de span HTTP de saída da parceira é a prova de que nada foi comprado nessa tentativa. Os atributos de domínio não incluem CPF, placa, quote_id nem chave Redis. Label partner é limitado pela configuração, não corpo da requisição. Eventos individuais para diagnóstico; não registrar payload. Amostragem total na PoC e exporter a cada 10 s; produção proposta amostrar 10% do tráfego saudável, preservar erros e eventos de proteção com política de tail sampling (proposta de evolução, não alteração do SDK). Métricas agregadas sem amostragem. Janela em Jaeger: Last Hour; PromQL consultas por 5 min, scrape 5 s na PoC.

| Alerta (proposta, regras operacionais ainda não provisionadas) | PromQL / limiar | Ação / responsável |
|---|---|---|
| Breaker persistentemente aberto por réplica | `min_over_time(quotation_breaker_state[10m]) == 1`, mantendo janela e validando transições por `sum by(partner,from,to)(increase(quotation_breaker_transitions_total[10m]))` | Plantonista investiga parceiro/timeout, confirma ausência de saída, aciona suporte parceiro após 10 min. Sondas rápidas podem não aparecer no gauge; muitas transições open também exigem investigação. |
| Hit rate baixo | `sum(rate(quotation_cache_lookups_total{result="hit"}[5m])) / sum(rate(quotation_cache_lookups_total[5m])) < 0.15` por 15 min com tráfego positivo em horário útil | SRE confere Redis/conectividade/expiração, produto confere perfil de recotação e preço. Não aumentar TTL automaticamente. |
| Parceiro lento | `histogram_quantile(0.95, sum by(partner,le)(rate(quotation_partner_duration_seconds_bucket[5m]))) > 1.8` por 5 min | SRE verifica latência/erros e concorrência; 1,8 s alerta antes do timeout 2 s. Slow esperado até 1,7 s, avaliar distribuição por fornecedor. |
| Cotação fora do SLO | `histogram_quantile(0.95,sum by(le)(rate(http_server_request_duration_seconds_bucket{http_request_method="POST",service_name="quotation-api"}[5m]))) > 4` por 5 min | Plantonista avalia entradas frias, timeouts e dependências; priorizar disponibilidade de pelo menos uma proposta. |
| Disponibilidade útil | razão de rate do contador `http_server_request_duration_seconds_count{http_request_method="POST",http_response_status_code="200"}` sobre rate total POST < 0,95 por 5 min (sem incluir 400/403 em SLO real, separar tráfego válido) | SRE aciona incidente; comercial informa corretoras. |

**Runbook — partner-degrading aberta por 10 min**. (1) Receber alerta, identificar instância/partner e horário; consultar estado e transições acima. Confirmar que 200 parcial preserva ofertas; verificar 502 sem oferta e p95. (2) No Jaeger, filtrar service quotation-api, operation POST /quotes, Last Hour; eventos breaker.short_circuit com partner-degrading devem ocorrer sem span HTTP para porta/host correspondente. Se houver chamada apesar de evento, abrir incidente de código. (3) Separar Redis down de problema externo: verificar hit/miss, logs de processo e health do Redis sem inspecionar dados de risco; consultar `/config` do mock no laboratório ou painel do parceiro em produção. Se p95 parceiro ultrapassa 1,8s, investigar concorrência; timeout de 2s vira falha. (4) Não reiniciar API repetidamente, não forçar fechamento, não aumentar timeout ou TTL para mascarar falhas, não chamar parceiro em loop. Aguardar sonda natural após 15s quando houver miss. Informar comercial sobre oferta parcial; depois de 10 min escalar integração/parceiro e SRE on-call, abrir ticket com IDs e horários de traces sem PII. (5) Confirmar recuperação pelo contador open→half_open→closed, duas janelas de 5 min sem novos alarmes, oferta recuperada e p95; fechar incidente com impacto, custo e plano preventivo. Se nenhuma oferta retornar, incidente crítico imediatamente.

**Mudança de TTL**: dono de produto propõe com dados de recotação por intervalos da mesma corretora, validação de contrato de validade e tamanho/custo por §8; encarregado aprova minimização, operação revisa capacidade/rollback. Parametrizar `CACHE_TTL_SECONDS` por PR revisado; nunca > 86400 s nem acima da validade real da origem. Testar expiração, isolamento, loadgen e métricas em staging; comparar coortes equivalentes em 5 dias úteis, preço vencido zero, sucesso e custo por apresentação. Rollout controlado, rollback configura valor anterior. Se reduzir prazo, **antes** da vigência aguardar expiração anterior ou purgar prefixo/tenant em janela coordenada (PoC não implementa invalidação ativa); uma alteração de configuração isolada não encurta entradas já gravadas. Prever cache frio e custo §7. Liberar se validade e segregação mantidas, margem melhora e completude não piora. Mudança urgente de revogação de tarifa exige purga operacional; não reusar vencidas.

## 7. Recuperação de desastres (metas propostas para produção)

| Classe | RTO | RPO | Por quê / teste |
|---|---|---|---|
| Cache Redis | 30 min para restaurar disponibilidade do cache, API degrada imediatamente | perda de todo conjunto ativo, até 300 s de dados no perfil padrão | Recalculável na origem; não restaurar backup vencido. Simular perda em staging e medir reaquecimento. |
| Estado breaker | 0 min adicional (reaprende em novo processo) | estado todo perdido | Efêmero; observar rajada e custo, não replicar estado nesta PoC. |
| Configuração/código | 30 min | 0 alterações versionadas e aprovadas | Reaplicar último Git/segredo em site alternativo, teste de failover trimestral. |
| Apresentação auditável | 30 min para retomar novas apresentações com armazenamento disponível; 4 h para restaurar consulta do acervo | 0 registros de apresentações confirmadas | Proposta de confirmação síncrona e WORM redundante; bloquear emissão se não conseguir registrar. Testar hashes e recuperação. |
| Telemetria diagnóstica | 1 h | até 5 min | Buffer/replicação de backend propostos; não substitui auditoria. |

**(a) Redis perdido.** A API permanece online; lookup vira miss, parceiro é chamado somente se permitido. Efeito primeiro em p95/concorrência, depois fatura: 120 mil apresentações/10 h → 12 mil/h, 36 mil consultas/h a R$ 0,04 = R$ 1.440/h a frio, contra R$ 1.224/h com 15% de hit (incremento R$ 216/h, R$ 108 por 30 min) ou R$ 1.008/h a 30% (R$ 432/h a mais). Ignoramos supressões do breaker para estimar limite superior de custo. 15% de hit implica +17,6% de misses, 30% implica +42,9%; 50% dobra, acima de 50% mais que dobra. Na carga quente da PoC, perda pode exceder muito isso; degrading afunda acima de cinco simultâneas, antes de chegar a fatura. O corretor vê tempo maior, propostas parciais ou recusa se todas falharem. SRE identifica misses/erros Redis, restaura processo vazio sem copiar dados vencidos, verifica health e curva de hit, observa breaker recuperar. Não forçar sondas ou bypass de proteção. Registrar impacto, aceitar reaquecimento natural.

**(b) Uma parceira fora seis horas úteis.** Propostas válidas daquela parceira vivem até 300 s no cache; depois faltam. Demais parceiras continuam, mantendo apresentação parcial e valor explícito de ausência. Sem nenhuma disponível, 502. Hipótese 72 mil apresentações em 6 h; duas seguradoras × 72 mil × 85% × R$ 0,04 = R$ 4.896 de compras, mais teto de 2.880 sondas em duas réplicas (6h/15s × 2) × R$ 0,04 = R$ 115,20; total até R$ 5.011,20 vs R$ 7.344 nominal saudável a 15% de hit. Chamadas inicialmente em voo podem acrescentar custo; estimativa de regime aberto, não limite global. Menos gasto não significa ganho: se 10% das apresentações deixarem de ser vendidas, receita potencial perdida R$ 1.800 (72 mil × 10% × R$ 0,25), além de conversão/comissão não modelada. Comercial avisa quebra de completude, integração acompanha parceira, on-call segue runbook §6, sonda no retorno valida e cache reaquece sem intervenção. Auditoria permanece obrigatória inclusive parcial.

**(c) Perda do site/região primária.** Falha de apresentação até ativar site nacional independente; objetivo RTO 30 min e RPO zero de apresentações confirmadas. Em 30 min úteis, até 6.000 apresentações não entregues × R$ 0,25 = R$ 1.500 de receita potencial perdida, além de cache frio por 30 min (+R$ 108 no caso base); site secundário reservado no orçamento §8 (R$ 1.200/mês). Primeiramente verificar WORM/cópia e chaves, promover recepção e confirmar escrita auditável; se não houver redundância necessária para RPO 0, manter recusa até restabelecer garantia, não declarar RTO cumprido à custa de dado perdido. Reimplantar configuração assinada, rotear tráfego, validar tenants, health, teste de cotação com origem e leitura de auditoria, observar p95/hit. Reconciliação de recibos antes de voltar ao site original, checkpoint e failback controlado. Teste trimestral com registro de tempo, zero perda confirmada e revisão de custo. O Compose local é efêmero e não demonstra estes RTO/RPO.

## 8. Tecnologias, custos e pessoal — modelo mensal em R$

Valores paramétricos para tomada de decisão, não cotação de mercado. Base comercial do [enunciado](enunciado.md): 120.000 × 22 = 2.640.000 apresentações/mês; receita 2.640.000 × R$ 0,25 = **R$ 660.000/mês**. Com três compras por apresentação, 7.920.000 consultas/mês × R$ 0,04 = **R$ 316.800/mês** (48% da receita). Esse é o cenário nominal, não a contabilidade efetiva da base que aborta quando uma falha; não atribuir toda compra evitada por circuito como ganho de cache. Supomos compra para miss permitido, sem desconto por breaker: cálculo conservador para demanda de 3 parceiros. Hit rate = fração das 7,92 milhões de lookups efetivamente atendidos por cache (não fração de apresentações ou repetição de placa entre tenants). Hipóteses 15% e 30% dentro dos cinco minutos (§1/4), validar com dados reais; não usar 90,95% medido na carga artificial.

| Cenário | Hit rate | Compras/mês = 7.920.000 × (1 - h) | Custo/mês × R$ 0,04 | Economia/mês versus zero | % receita |
|---|---:|---:|---:|---:|---:|
| Hoje nominal | 0% | 7.920.000 | 316.800 | 0 | 48,00% |
| Base | 15% | 6.732.000 | 269.280 | 47.520 | 40,80% |
| Otimista | 30% | 5.544.000 | 221.760 | 95.040 | 33,60% |

### Infraestrutura proposta incremental (estimativa, sem contratação)

| Item / capacidade | Quantidade × hipótese unitária | R$/mês |
|---|---|---:|
| API: distribuição e margem de pico, começar com 2 vCPU/4 GiB por réplica e reavaliar carga real | 2 × 600 | 1.200 |
| Redis primário + réplica/failover (1 GiB cada, estimativa: 36 mil entradas/h máx × 5/60 h = 3 mil entradas em média a frio, 2 KiB por entrada ~6 MiB, margem para picos/overhead) | 2 × 450 | 900 |
| Collector e backends, duas unidades de 4 vCPU/8 GiB totais estimadas; métricas 30 dias, traces 7 dias, 10% saudáveis e preservação de erros; 2 KiB/span médio × 4 spans × 2,64 mi × 10% ≈ 2,16 GB/mês antes de erros/overhead. Medir cardinalidade e dimensionar. | 2 × 400 | 800 |
| Auditoria WORM: ingestão, verificação, requisições e serviço de chaves (armazenamento variável abaixo) | 1 × 300 | 300 |
| Reserva de capacidade site secundário e réplica independente | 1 × 1.200 | 1.200 |
| LB, rede, egress e DNS | 1 × 500 | 500 |
| **Fixo** | | **4.900** |

Custos não validados com fornecedor. Estimativas de recursos e preços são hipótese de orçamento; testes de carga com cardinalidade/volume reais, transferência entre sites, impostos e contrato WORM devem ser validados antes da aprovação.

### Auditoria: custo por apresentação, não por compra

2.640.000 apresentações/mês × 2.048 bytes × 2 cópias / 10^9 = 10,81344 GB adicionados/mês. Armazenamento hipotético R$ 0,20/GB-mês por cópia (o volume já inclui duas). Retenção 60 meses. 100% de apresentações auditadas, inclusive as servidas de cache ou parciais; número de registros independe de h. Auditoria de erro sem apresentação não incluída neste modelo, medir à parte. Não há compressão assumida.

| Marco | Apresentações acumuladas | Volume primário GB | Total GB 2 cópias | Armazenamento mensal ao fim | Armazenamento naquele ano (média mensal crescente × 12) | Ano incluindo ingestão fixa 300 × 12 |
|---|---:|---:|---:|---:|---:|---:|
| Ano 1 (mês 12) | 31.680.000 | 64,88 | 129,76 | 25,95 | 168,69 | 3.768,69 |
| Ano 5 (mês 60) | 158.400.000 | 324,40 | 648,81 | 129,76 | 1.414,40 | 5.014,40 |

Fórmula ano 1: 10,81344 × 0,20 × (1+...+12). Ano 5: mesmo fator × (49+...+60). Após mês 60, retenção em janela móvel e descarte conforme §5/7. Se o tamanho duplicar, armazenamento variável dobra; impedir apresentação sem WORM confirmado é uma consequência operacional proposital.

### Pessoas e payback

Construção (investimento em implantação real, além da PoC): 1 dev backend × R$ 18 mil/mês × 1 mês = 18.000; 0,5 arquiteto × 25.000 = 12.500; 0,5 SRE × 18.000 = 9.000; 0,25 encarregado/compliance × 17.000 = 4.250. **R$ 43.750** em um mês; 2,25 pessoas-equivalentes, quatro papéis. Operação mensal: 0,4 SRE × 18.000 = 7.200, 0,2 dev × 18.000 = 3.600, 0,1 encarregado × 17.000 = 1.700: **R$ 12.500/mês**. São custos carregados assumidos; plantão 24h compartilhado com operação existente, não sete dias de uma única pessoa. Se equipe exclusiva for necessária, reorçar.

Custo incremental recorrente no mês 12 = 4.900 + 12.500 + 25,95 = **17.425,95** (mês 60 = 17.529,76; storage já contabilizado, não duplicar ingestão). Economia líquida base = 47.520 − 17.425,95 = **30.094,05/mês**, otimista = 95.040 − 17.425,95 = **77.614,05/mês**. Payback simples após o início da operação = 43.750/30.094,05 = **1,45 meses** (base) e 0,56 mês (otimista), mais aproximadamente um mês da construção até iniciar operação. Taxa mínima de hit para cobrir custo recorrente = 17.425,95/316.800 ≈ 5,50%; a 5%, economia R$ 15.840 < custo recorrente. Nem todo custo de infraestrutura seria realmente incremental em plataforma existente; usamos o subtotal inteiro por prudência. Custos não cobrem tributação/contingências nem receitas não realizadas; §7 modela impacto de desastre. Veredito: aprovar piloto com monitoramento de hit rate, completude e validade; autorizar produção só se o pressuposto de recotação e o controle de auditoria forem confirmados. Não sacrificar segregação, validade ou retenção para atingir payback.
