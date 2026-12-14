.PHONY: build web test run clean

build: web
	CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o ayar ./cmd/ayar

web:
	cd web && npm ci && npm run build

test:
	go test -race ./...

run: build
	./ayar serve

clean:
	rm -rf ayar web/node_modules
