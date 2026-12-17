.PHONY: dev deploy deploy-prod admin-recover
dev:
	python3 scripts/launch.py dev
deploy:
	python3 scripts/launch.py deploy
deploy-prod:
	python3 scripts/deploy_prod.py
admin-recover:
	python3 scripts/launch.py recover

.PHONY: dev-admin-recover
dev-admin-recover:
	python3 scripts/launch.py dev-recover

.PHONY: prepare-prod
prepare-prod:
	python3 -B scripts/prepare_prod.py
