#!/usr/bin/env bash
# check-recipe.test.sh: check-recipe.sh accepts compose.yaml and rejects
# each forbidden variant of it.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
ok=0

override="$here/../docker-compose.nebraska.yml"
for f in "$here/compose.yaml" "$override"; do
	"$here/check-recipe.sh" "$f" || { echo "FAIL: $f itself is rejected"; exit 1; }
done

reject() { # name sed-expression [file]
	sed -e "$2" "${3:-$here/compose.yaml}" >"$tmp/$1.yaml"
	if "$here/check-recipe.sh" "$tmp/$1.yaml" 2>/dev/null; then
		echo "FAIL: $1 accepted"; ok=1
	fi
}
reject noop-auth 's/-auth-mode=oidc/-auth-mode=noop/'
reject missing-auth '/-auth-mode=/d'
reject literal-secret 's/\${NEBRASKA_DB_PASSWORD:?required}@/hunter2@/'
reject default-secret 's/\${NEBRASKA_DB_PASSWORD:?required}$/${NEBRASKA_DB_PASSWORD:-changeme}/'
reject postgres-port 's/^    healthcheck:/    ports: ["5432:5432"]\n    healthcheck:/'
# Bypasses found in the 003 security review (T067):
reject commented-auth 's/- -auth-mode=oidc/# - -auth-mode=oidc/'
reject second-auth 's/- -auth-mode=oidc/- -auth-mode=oidc\n      - -auth-mode=${NEBRASKA_AUTH:?x}/'
reject prefixed-secret 's/POSTGRES_PASSWORD: \${NEBRASKA_DB_PASSWORD:?required}/POSTGRES_PASSWORD: hunter2${NEBRASKA_DB_PASSWORD:?required}/'
reject renamed-db-port 's/^  postgres:/  db:/;s/^    healthcheck:/    ports: ["5432:5432"]\n    healthcheck:/'
reject db-host-network 's/^    networks: \[internal\]$/    network_mode: host/'
reject db-public-network 's/^    networks: \[internal\]$/    networks: [internal, public]/'
# The prod override (deploy/docker-compose.nebraska.yml):
reject override-noop 's/-auth-mode=oidc/-auth-mode=noop/' "$override"
reject override-literal-db-password 's/\$\$(cat \/run\/secrets\/nebraska_db_password)/hunter2/' "$override"
reject override-literal-pg-password 's#POSTGRES_PASSWORD_FILE: /run/secrets/nebraska_db_password#POSTGRES_PASSWORD: hunter2#' "$override"
reject override-db-port 's/^    networks: \[nebraska-internal\]$/    networks: [nebraska-internal]\n    ports: ["5432:5432"]/' "$override"
reject override-db-egress 's/^    networks: \[nebraska-internal\]$/    networks: [nebraska-internal, nebraska-egress]/' "$override"
reject override-db-egress-block 's/^    networks: \[nebraska-internal\]$/    networks:\n      - nebraska-internal\n      - nebraska-egress/' "$override"
sed 's/^    networks: \[nebraska-internal\]$/    networks:\n      - nebraska-internal/' "$override" >"$tmp/block.yaml"
"$here/check-recipe.sh" "$tmp/block.yaml" || { echo "FAIL: block-style internal network rejected"; ok=1; }
[ "$ok" = 0 ] && echo "check-recipe: all cases pass"
exit "$ok"
