.PHONY: test lint build demo demo-json clean

test:
	go test -race -v ./...

lint:
	go vet ./...

build:
	go build -o bin/employee-onboarding-agent .

demo:
	go run . --role "backend engineer" --location remote --start-date 2026-03-02

demo-json:
	go run . --role "sales" --location onsite --start-date 2026-03-02 --format json

clean:
	rm -rf bin coverage.out
