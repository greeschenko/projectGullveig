build:
	go build -o gullveig ./cmd/app

gullveigd:
	go build -o gullveigd ./cmd/gullveigd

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

lint:
	golangci-lint run ./...

vet:
	go vet ./...

fmt:
	gofmt -l .

fresh: clean
	rm -f orders_state.json pnl_state.json

clean:
	rm -f gullveig gullveig-check gullveig-backtest gullveigd orders_state.json pnl_state.json bot.log

.PHONY: build gullveigd run daemon check backtest test lint vet fmt clean fresh
