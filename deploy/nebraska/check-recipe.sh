#!/usr/bin/env bash
# check-recipe.sh: guards the Nebraska compose files (constitution IV,
# tasks T048 and T067). Fails when a file:
#   - runs Nebraska without exactly one -auth-mode=oidc|github (or with noop);
#   - gives a secret a literal or default value instead of ${VAR:?...} or a
#     Docker secret file;
#   - lets a postgres service publish a port, use host networking or join
#     a public network.
# A guard against mistakes in these files, not a security control: it does
# not see other overrides or the deployed environment.
# Usage: check-recipe.sh [compose file...]  (default: this directory's
# compose.yaml and deploy/docker-compose.nebraska.yml)
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
[ "$#" -gt 0 ] || set -- "$here/compose.yaml" "$here/../docker-compose.nebraska.yml"
fail=0

check_file() {
	local file=$1 clean modes item key value shown rest
	err() { echo "check-recipe: $file: $*" >&2; fail=1; }
	[ -f "$file" ] || { err "not found"; return; }

	# Comments never count: drop full-line and trailing comments first.
	clean=$(sed -e '/^[[:space:]]*#/d' -e 's/[[:space:]]#.*$//' "$file")

	# 1. Authentication: exactly one, literal -auth-mode=oidc|github (Go's flag
	# package lets a later flag win, and an interpolated mode could be noop).
	if grep -Eiq '\bnoop\b' <<<"$clean"; then
		err "noop auth mode is not allowed"
	fi
	modes=$(grep -Eo -- '-auth-mode[= ][^[:space:]"]*' <<<"$clean" || true)
	if [ "$(grep -c . <<<"$modes" || true)" != 1 ] || ! grep -Eqx -- '-auth-mode=(oidc|github)' <<<"$modes"; then
		err "nebraska must run with exactly one literal -auth-mode=oidc or -auth-mode=github"
	fi

	# 2. Secrets: a secret-named key or flag takes its value only from
	# ${VAR:?...}, a Docker secret file (/run/secrets/...) or
	# $(cat /run/secrets/...); inside a URL only the password may be secret.
	secret_re='(secret|password|passwd|crypt-key|DB_URL|_KEY)'
	source_re='\$\{[A-Z0-9_]+:\?[^}]*\}|\$\$?\(cat /run/secrets/[A-Za-z0-9_.-]+\)'
	while IFS= read -r line; do
		item=$(sed -E 's/^[[:space:]]*(-[[:space:]]+)?//' <<<"$line")
		key=$(grep -Eo '^-{0,2}[A-Za-z0-9_.-]+[[:space:]]*[=:]' <<<"$item" | sed -E 's/[[:space:]]*[=:]$//' || true)
		[ -n "$key" ] && grep -Eiq "$secret_re" <<<"$key" || continue
		value=$(sed -E 's/^[[:space:]]*[=:][[:space:]]*//' <<<"${item#"$key"}")
		[ -n "$(tr -d "[:space:]\"'" <<<"$value")" ] || continue # a mapping header
		shown=$(sed 's/^[[:space:]]*//' <<<"$line")
		rest=$(sed -E "s#$source_re##g; s/[[:space:]\"']//g" <<<"$value")
		if grep -Eq '\$\{[A-Z0-9_]+:?-' <<<"$value"; then
			err "secret with a default value: $shown"
		elif [[ $value == /run/secrets/* ]]; then
			: # a Docker secret file
		elif ! grep -Eq "$source_re" <<<"$value"; then
			err "secret without \${VAR:?} or /run/secrets: $shown"
		elif [[ $value == *://* ]]; then
			grep -Eq '://[^/@:]*:[^/@]+@' <<<"$rest" && err "URL with a literal password: $shown"
		elif [ -n "$rest" ]; then
			err "secret with literal text around its source: $shown"
		fi
	done <<<"$clean"

	# 3. The database (any service running a postgres image, whatever its
	# name) publishes no port, uses no host networking, and joins only
	# networks declared internal: true (so never the default network).
	if ! awk '
		function flush() {
			if (block ~ /image:[^\n]*postgres/) dbs[++ndb] = block
			block = ""
		}
		/^[^[:space:]]/ { flush(); section = $1; next }
		section == "services:" && /^  [^[:space:]]/ { flush() }
		section == "services:" { block = block "\n" $0 }
		section == "networks:" && /^  [^[:space:]]/ { net = $1; sub(":.*", "", net) }
		section == "networks:" && /^    internal:[[:space:]]*true/ { internal[net] = 1 }
		END {
			flush()
			for (d = 1; d <= ndb; d++) {
				b = dbs[d]
				if (b ~ /\n[[:space:]]+(ports|network_mode)[[:space:]]*:/) exit 1
				if (!match(b, /\n    networks:[^\n]*/)) exit 1
				list = substr(b, RSTART, RLENGTH); sub(/.*networks:/, "", list)
				if (list !~ /\[/) { # block style: the "- name" lines after it
					list = substr(b, RSTART + RLENGTH)
					sub(/\n    [^ -][^\n]*.*/, "", list)
				}
				gsub(/[][,]/, " ", list)
				gsub(/(^|[[:space:]])-[[:space:]]/, " ", list) # "- name" markers only
				n = split(list, names, /[[:space:]]+/)
				seen = 0
				for (i = 1; i <= n; i++) if (names[i] != "") {
					seen++
					if (!(names[i] in internal)) exit 1
				}
				if (!seen) exit 1
			}
		}' <<<"$clean"; then
		err "a postgres service must not publish ports or use host networking, and must join only internal: true networks"
	fi
}

for f in "$@"; do
	check_file "$f"
done
exit "$fail"
