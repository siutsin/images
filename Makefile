.PHONY: lint-markdown
lint-markdown: ## Check Markdown files with markdownlint
	@echo "Checking Markdown files..."
	@command -v markdownlint >/dev/null 2>&1 || { echo "markdownlint is required; install it before running make test"; exit 1; }
	@markdownlint "**/*.md" --ignore node_modules/
	@echo "Markdown linting passed!"

.PHONY: lint-zizmor
lint-zizmor: ## Run zizmor audit on workflows
	@echo "Running zizmor audit..."
	@zizmor --no-config --min-severity high .

.PHONY: lint-yaml
lint-yaml: ## Check YAML files with yamllint
	@echo "Checking YAML files..."
	@command -v yamllint >/dev/null 2>&1 || { echo "yamllint is required; install it before running make test"; exit 1; }
	@yamllint .github/workflows/
	@echo "YAML linting passed!"

.PHONY: lint-docker
lint-docker: ## Check Dockerfiles with hadolint
	@echo "Checking Dockerfiles..."
	@command -v hadolint >/dev/null 2>&1 || { echo "hadolint is required; install it before running make test"; exit 1; }
	@find images -name Dockerfile -print0 | xargs -0 hadolint
	@echo "Dockerfile linting passed!"

.PHONY: lint-go
lint-go: ## Check Go code with golangci-lint
	@echo "Checking Go code..."
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint is required; run mise install"; exit 1; }
	@cd images/proton-mail-mcp && golangci-lint run ./...
	@echo "Go linting passed!"

.PHONY: test-go
test-go: ## Test Go code
	@echo "Testing Go code..."
	@cd images/proton-mail-mcp && go test -race ./...
	@echo "Go tests passed!"

.PHONY: test
test: lint-markdown lint-yaml lint-docker lint-zizmor lint-go test-go
	@echo "All validation and quality checks passed!"
