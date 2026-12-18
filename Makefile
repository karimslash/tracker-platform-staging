.PHONY: build test race fuzz demo tidy

build:
	go build -o bin/listener ./cmd/listener
	go build -o bin/simulator ./cmd/simulator

test:
	go test ./... -count=1

race:
	go test ./... -race -count=1

fuzz:
	go test ./internal/protocol -run=^$ -fuzz=FuzzParseFrame -fuzztime=30s
	go test ./internal/protocol -run=^$ -fuzz=FuzzStreamDecoder -fuzztime=30s

demo: build
	./bin/listener -addr 127.0.0.1:5000 -http 127.0.0.1:18080 -devices deploy/devices.json -data data &
	sleep 1
	./bin/simulator -addr 127.0.0.1:5000 -devices deploy/devices.json -interval 1s -duration 15s
	curl -s 127.0.0.1:18080/healthz

tidy:
	gofmt -l -w .
	go vet ./...
