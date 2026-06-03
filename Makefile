.PHONY: run build test docker-build docker-run ngrok

# Runs the Go application locally using the .env file
run:
	@echo "Starting HevyBot locally on port 8080..."
	go run cmd/bot/main.go

# Builds the Go binary
build:
	go build -o bin/bot cmd/bot/main.go

# Runs the test suite
test:
	go test -v ./...

# Builds the Docker image locally
docker-build:
	docker build -t hevybot:latest .

# Runs the Docker container mirroring Koyeb (512MB RAM limit)
docker-run:
	docker-compose up --build

# Instruction for webhook tunneling
ngrok:
	@echo "Starting ngrok tunnel on port 8080..."
	@echo "CRITICAL: Remember to update your Telegram Bot webhook and Hevy webhook to point to your new ngrok URL!"
	ngrok http 8080
