.PHONY: test train images kind-load deploy sample undeploy run-local

test:
	go vet ./...
	go test -race ./...

train:
	go run ./cmd/train

images:
	docker build -f Dockerfile.operator -t modelserve-operator:dev .
	docker build -f Dockerfile.model-server -t model-server:dev .

kind-load: images
	kind load docker-image modelserve-operator:dev model-server:dev

deploy:
	kubectl apply -f config/crd/
	kubectl apply -f config/rbac/
	kubectl apply -f config/manager/

sample:
	kubectl apply -f config/samples/

undeploy:
	kubectl delete -f config/samples/ --ignore-not-found
	kubectl delete -f config/manager/ -f config/rbac/ -f config/crd/ --ignore-not-found

# Run the operator on your machine against the current kubectl context.
run-local:
	kubectl apply -f config/crd/
	@echo "In another terminal run: kubectl proxy --port=8001"
	go run ./cmd/operator --api http://127.0.0.1:8001 --health-addr :18081
