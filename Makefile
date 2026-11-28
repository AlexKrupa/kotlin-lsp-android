.PHONY: check lint test test-lua test-gradle

check: lint test test-lua

lint:
	golangci-lint run ./...

test:
	go test -race ./...

test-lua:
	for spec in tests/*_spec.lua; do nvim --clean --headless -l $$spec || exit 1; done

# Needs ANDROID_HOME.
test-gradle:
	cd gradle-test && ./gradlew test
