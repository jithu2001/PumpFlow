.PHONY: build frontend test integration migrate generate clean
build: frontend
	go build -trimpath -o pumpflow ./cmd/pumpflow
frontend:
	cd web && npm ci && npm run build
	touch web/dist/.gitkeep
test:
	go test ./...
integration:
	@test -n "$(TEST_DATABASE_URL)" || (echo 'Set TEST_DATABASE_URL to a disposable PostgreSQL database' && exit 1)
	go test -count=1 ./...
generate:
	sqlc generate
migrate:
	go run ./cmd/pumpflow migrate
clean:
	rm -f pumpflow
