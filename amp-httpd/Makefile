.DEFAULT_GOAL := target/amp-httpd-rpi
.PHONY: test clean fmt deploy

go.mod:
	GOOS=linux GOARCH=arm64 docker-compose run --rm go mod init github.com/munkyboy/rpi-music/amp-httpd

go.sum: go.mod
	GOOS=linux GOARCH=arm64 docker-compose run --rm go mod download

test:
	GOOS=linux GOARCH=arm64 docker-compose run --rm go test -v ./...

target/amp-httpd-rpi: go.mod go.sum *.go
	@mkdir -p target &> /dev/null
	GOOS=linux GOARCH=arm64 docker-compose run --rm go build -v -o target/amp-httpd-rpi .

clean:
	rm -rf target

fmt:
	docker-compose run --rm go fmt .

DEPLOY_HOST=pi-music.local
deploy: target/amp-httpd-rpi
	@echo "deploying amp-httpd-rpi to $(DEPLOY_HOST)"
	scp $< $(DEPLOY_HOST):~/amp-httpd-rpi
	ssh $(DEPLOY_HOST) "sudo systemctl stop amp && sudo mv ~/amp-httpd-rpi /usr/local/bin/amp-httpd-rpi && sudo systemctl start amp"