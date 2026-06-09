build:
	go build -o gullveig ./cmd/app

run: build
	./gullveig

check:
	go build -o gullveig-check ./cmd/check

test:
	go test ./... -v

lint:
	golangci-lint run ./...

fresh: clean
	rm -f orders_state.json pnl_state.json

clean:
	rm -f gullveig gullveig-check orders_state.json pnl_state.json bot.log

.PHONY: build run check test lint clean fresh

