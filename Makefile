build:
	go build -o gullveig ./cmd/app

run: build
	./gullveig

check:
	go build -o gullveig-check ./cmd/check

backtest:
	go build -o gullveig-backtest ./cmd/backtest

test:
	go test ./... -v

lint:
	golangci-lint run ./...

vet:
	go vet ./...

fmt:
	gofmt -l .

fresh: clean
	rm -f orders_state.json pnl_state.json

clean:
	rm -f gullveig gullveig-check gullveig-backtest orders_state.json pnl_state.json bot.log

.PHONY: build run check backtest test lint vet fmt clean fresh
