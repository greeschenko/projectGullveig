build:
	go build -o gullveig ./cmd/app

gullveigd:
	go build -o gullveigd ./cmd/gullveigd

mcp:
	go build -o gullveig-mcp ./cmd/gullveig-mcp

pairs:
	go build -o gullveig-pairs ./cmd/pairs

pairswf:
	go build -o gullveig-pairswf ./cmd/pairswf

run: build
	./gullveig

daemon: gullveigd
	./gullveigd

check:
	go build -o gullveig-check ./cmd/check

backtest:
	go build -o gullveig-backtest ./cmd/backtest

test:
	go test ./... -v

race:
	go test ./... -count=1 -race

smoke:
	./scripts/smoke.sh

screenshots:
	./scripts/screenshots.sh

backup:
	./scripts/backup.sh

lint:
	golangci-lint run ./...

vet:
	go vet ./...

fmt:
	gofmt -l .

cover:
	go test ./... -coverprofile=coverage.out
	go tool cover -func=coverage.out | tail -1

e2e:
	cd e2e && npx playwright test

fresh: clean
	rm -f orders_state.json pnl_state.json

clean:
	rm -f gullveig gullveig-check gullveig-backtest gullveigd gullveig-mcp gullveig-pairs gullveig-pairswf orders_state.json pnl_state.json bot.log

.PHONY: build gullveigd mcp pairs pairswf run daemon check backtest test race smoke screenshots backup lint vet fmt cover e2e clean fresh
