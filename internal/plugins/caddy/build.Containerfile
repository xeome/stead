{{- /* Nothing for settings that the Caddyfile's checks refuse. */ -}}
{{- if eq (printf "%T" .settings) "map[string]interface {}"}}{{with index .settings "version" -}}
FROM {{pin (printf "docker.io/library/caddy:%v-builder" .)}} AS caddy
RUN <<'EOF'
set -eu
export LC_ALL=C
# A module with no version, or with a branch name, would build whatever is newest. POSIX sh only: the builder image has no bash.
pinned() {
	case $1 in
	*[!0-9a-f]*) ;;
	*) [ ${#1} -ge 7 ] && [ ${#1} -le 40 ]; return ;;
	esac
	case $1 in v*) ;; *) return 1 ;; esac
	tag=${1#v}; core=${tag%%-*}; pre=${tag#"$core"}
	case $core in *[!0-9.]*|.*|*.|*..*|*.*.*.*) return 1 ;; *.*.*) ;; *) return 1 ;; esac
	case $pre in ''|-?*) ;; *) return 1 ;; esac
	case $pre in *[!0-9A-Za-z.-]*) return 1 ;; esac
}
set --
# The settings come as lines to read, so the shell never parses them.
{
	IFS= read -r version
	while IFS= read -r m; do
		case $m in
		?*@?*) ;;
		*) printf '%s\n' "caddy: modules: want path@version, got $m" >&2; exit 1 ;;
		esac
		if ! pinned "${m#*@}"; then
			printf '%s\n' "caddy: modules: want a pinned version (a vX.Y.Z tag or a commit hash), got $m" >&2; exit 1
		fi
		set -- "$@" --with "$m"
	done
} <<'SETTINGS'
{{.}}
{{$modules := index $.settings "modules"}}{{if eq (printf "%T" $modules) "[]interface {}"}}{{range $modules}}{{.}}
{{end}}{{end}}SETTINGS
CGO_ENABLED=0 xcaddy build "v$version" "$@" --output /usr/bin/caddy
EOF
{{end}}{{end}}