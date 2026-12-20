# Como a execução sem Docker foi realizada

O requisito normal é Compose v2 (ver README). Neste host não havia Docker disponível. Para não substituir as evidências por números do roteiro, usei os binários Go e serviços reais locais. A seguir estão os comandos equivalentes usados, com caminhos simbólicos para diretórios temporários; não é necessário esse procedimento se houver Docker. Datas/épocas em cada relatório e JSON; perfis dos mocks exatamente iguais aos de docker-compose.yml.

1. No estado original (antes de qualquer alteração), `go version` = go1.25.0 linux/amd64, `go build -o /tmp/prumo-before/ ./cmd/...`. Após terminar código, `go build -o /tmp/prumo-after/ ./cmd/...`. O binário de carga/mocks não foi alterado; cada sessão usa seus processos novos do zero.
2. Serviços nativos: Jaeger all-in-one da imagem 1.65.0, binário otelcol-contrib da imagem 0.116.1 (o executável anuncia 0.116.0), Prometheus da imagem v3.1.0. Redis 7.0.15 de pacote Debian, família mesma major do Compose (7-alpine é tag móvel). Collector e Prometheus usam configs originais com substituições **apenas** de rede em arquivos temporários:

```sh
sed 's/jaeger:4317/127.0.0.1:14317/' deploy/otel/collector.yaml > /tmp/prumo-collector.yaml
sed 's/otel-collector:/127.0.0.1:/g' deploy/prometheus/prometheus.yml > /tmp/prumo-prometheus.yml
jaeger --collector.otlp.enabled=true --collector.otlp.grpc.host-port=127.0.0.1:14317 --collector.otlp.http.host-port=127.0.0.1:14318 &
otelcol --config=/tmp/prumo-collector.yaml &
prometheus --config.file=/tmp/prumo-prometheus.yml --storage.tsdb.path=/tmp/prumo-fresh-tsdb --storage.tsdb.retention.time=1h --web.listen-address=127.0.0.1:9090 &
redis-server --bind 127.0.0.1 --port 6379 --save "" --appendonly no &
```

No antes, Redis não foi necessário porque a API original não o acessa; no depois rodou com persistência desativada, como no Compose. Em cada sessão, escolher `B=/tmp/prumo-before` ou `B=/tmp/prumo-after` e iniciar os processos:

```sh
env PORT=9001 PARTNER_NAME=partner-slow PARTNER_SEED=20260729 PARTNER_LATENCY_MS=1500 PARTNER_JITTER_MS=200 "$B/partner-mock" &
env PORT=9002 PARTNER_NAME=partner-flaky PARTNER_SEED=20260729 PARTNER_LATENCY_MS=150 PARTNER_JITTER_MS=50 PARTNER_FAILURE_RATE=0.4 PARTNER_FAILURE_STATUS=503 "$B/partner-mock" &
env PORT=9003 PARTNER_NAME=partner-degrading PARTNER_SEED=20260729 PARTNER_LATENCY_MS=120 PARTNER_JITTER_MS=40 PARTNER_DEGRADE_AFTER=5 PARTNER_DEGRADE_STEP_MS=300 PARTNER_DEGRADE_CAP_MS=6000 "$B/partner-mock" &
env PARTNER_ENDPOINTS='partner-slow=http://127.0.0.1:9001,partner-flaky=http://127.0.0.1:9002,partner-degrading=http://127.0.0.1:9003' OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4317 "$B/quotation-api" &
# Aguardar GET /healthz de cada mock e API, /-/ready do Prometheus, /api/services do Jaeger.
"$B/loadgen" # sem flags: exatamente a carga padrão
```

3. Aguardar 15 s após carga, coletar via APIs Jaeger e Prometheus como descrito no [índice](README.md). Depois (somente sessão após) rodar suplemento e sondas; aguardar 15 s e coletar estado, contador de transições e latência. Nenhuma variável de perfil foi modificada.
4. Encerrar todos os processos de uma sessão e remover o TSDB temporário antes de iniciar outra para garantir séries limpas. Em Compose, `make down` cumpre este papel. Scripts de captura geraram JSONs reais, que os gráficos leem sem gerar dados sintéticos. Relatórios trazem início/fim registrados no host.

Limitações metodológicas: medição de processos em vez de rede de contêineres; Redis 7.0.15 em vez do digest móvel de 7-alpine; scheduling/recursos de host dependem do ambiente. Comparação mantém a mesma condição de execução da API e mocks, mas deve ser repetida com Docker no ambiente de entrega se o avaliador exigir literalmente `make reproduce` sob Compose. A imagem e as dependências estão previstas no Dockerfile e compose; execução Docker não foi verificada neste host.
