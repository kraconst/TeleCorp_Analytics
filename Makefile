.PHONY: test vet build sim up down logs reset-demo

test:
	go test -race ./...

vet:
	go vet ./...

build:
	go build ./...

sim:
	go run ./cmd/sim $(SIM_ARGS)

up:
	mkdir -p frontend/dist
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f

# WARNING: Destructive! Deletes the local postgres_data volume and recreates the demo database.
# NEVER run reset-demo against a production database.
reset-demo:
	mkdir -p frontend/dist
	docker compose down -v && docker compose up -d --build
