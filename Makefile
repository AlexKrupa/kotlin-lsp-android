.PHONY: check lint test test-lua test-gradle test-server

check: lint test test-lua

lint:
	golangci-lint run ./...

test:
	go test -race ./...

test-lua:
	for spec in integrations/neovim/tests/*_spec.lua; do nvim --clean --headless -l $$spec || exit 1; done

# Needs ANDROID_HOME.
test-gradle:
	cd gradle-test && ./gradlew test
	KOTLIN_LSP_TEST_GRADLE=1 go test -count=1 -run AGP ./internal/rclass

# Needs ANDROID_HOME, and an installed kotlin-lsp or KOTLIN_LSP_SERVER.
test-server:
	KOTLIN_LSP_TEST_REAL_SERVER=1 go test -count=1 -timeout 30m -v ./internal/realserver
