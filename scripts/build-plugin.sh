#!/bin/sh
# Build do plugin do Herdr (o [[build]] do herdr-plugin.toml): gera bin/orq na raiz do plugin.
#
# O build não recebe o contexto do plugin e pode rodar com PATH curto, então o go é procurado
# no PATH e, depois, nos lugares em que ele costuma ser instalado. Precisa de Go 1.27 ou mais
# novo; ORQ_GO aponta outro binário.
set -eu
cd "$(dirname "$0")/.."

go_bin=${ORQ_GO:-}
if [ -z "$go_bin" ]; then
	go_bin=$(command -v go 2>/dev/null || true)
fi
if [ -z "$go_bin" ]; then
	usuario=${USER:-$(id -un 2>/dev/null || true)}
	for c in /usr/local/go/bin/go "$HOME/go/bin/go" "$HOME/.local/go/bin/go" "$HOME/sdk/go/bin/go" \
		"$HOME/.nix-profile/bin/go" "/etc/profiles/per-user/$usuario/bin/go" \
		/nix/var/nix/profiles/default/bin/go /run/current-system/sw/bin/go \
		/home/linuxbrew/.linuxbrew/bin/go /opt/homebrew/bin/go /usr/lib/go/bin/go /usr/bin/go; do
		if [ -x "$c" ]; then
			go_bin=$c
			break
		fi
	done
fi
if [ -z "$go_bin" ]; then
	echo "orq: go não encontrado (PATH, /usr/local/go/bin, ~/go/bin, ~/.nix-profile/bin, /home/linuxbrew/.linuxbrew/bin…); instale Go 1.27+ ou defina ORQ_GO" >&2
	exit 1
fi

versao=${ORQ_VERSION:-}
commit=
if command -v git >/dev/null 2>&1 && git rev-parse --git-dir >/dev/null 2>&1; then
	commit=$(git rev-parse HEAD 2>/dev/null || true)
	if [ -z "$versao" ]; then
		tag=$(git describe --tags --exact-match 2>/dev/null || true)
		if [ -n "$tag" ]; then
			versao=${tag#production-}
			versao=${versao#v}
		else
			versao=$(TZ=America/Sao_Paulo git show -s --format=%cd --date=format-local:%Y.%m.%d HEAD 2>/dev/null || true)
		fi
		if [ -n "$versao" ] && [ -n "$(git status --porcelain --untracked-files=no 2>/dev/null || true)" ]; then
			versao="${versao}-dirty"
		fi
	fi
fi
if [ -z "$versao" ]; then
	versao=dev
fi

mkdir -p bin
CGO_ENABLED=0 "$go_bin" build -trimpath -ldflags "-X github.com/BasisTI/orq/internal/cli.Version=$versao -X github.com/BasisTI/orq/internal/cli.Commit=$commit" -o bin/orq ./cmd/orq
echo "orq: bin/orq $versao ($("$go_bin" version))"

# Na instalação do plugin pelo Herdr (ou com ORQ_INSTALAR_LINK=1), mantém o link estável
# (<estado>/bin/orq -> <plugin>/bin/orq) e sincroniza ~/.local/bin/orq sem sobrescrever um
# binário regular instalado à mão.
raiz_atual=$(pwd)
instalar_link=${ORQ_INSTALAR_LINK:-}
case "$raiz_atual" in
	*/github-installations/*|*/herdr/plugins/*) instalar_link=1 ;;
esac
if [ "$instalar_link" = "1" ] && [ "${ORQ_SEM_LINK:-}" != "1" ]; then
	estado_dir=
	if [ -n "${ORQ_STATE_DIR:-}" ]; then
		case "$ORQ_STATE_DIR" in
			/*) estado_dir=$ORQ_STATE_DIR ;;
		esac
	elif [ -n "${XDG_STATE_HOME:-}" ]; then
		case "$XDG_STATE_HOME" in
			/*) estado_dir="$XDG_STATE_HOME/orq" ;;
		esac
	fi
	if [ -z "$estado_dir" ] && [ -n "${HOME:-}" ]; then
		case "$HOME" in
			/*) estado_dir="$HOME/.local/state/orq" ;;
		esac
	fi
	if [ -n "$estado_dir" ]; then
		link_estavel="$estado_dir/bin/orq"
		mkdir -p "$estado_dir/bin"
		ln -s "$raiz_atual/bin/orq" "$link_estavel.tmp.$$" && mv "$link_estavel.tmp.$$" "$link_estavel"
		if [ -n "${HOME:-}" ]; then
			local_bin="$HOME/.local/bin"
			link_path="$local_bin/orq"
			if [ ! -e "$link_path" ] && [ ! -L "$link_path" ]; then
				mkdir -p "$local_bin"
				ln -s "$link_estavel" "$link_path.tmp.$$" && mv "$link_path.tmp.$$" "$link_path"
			elif [ -L "$link_path" ]; then
				alvo_path=$(readlink "$link_path" 2>/dev/null || true)
				case "$alvo_path" in
					"$link_estavel"|*/github-installations/*/bin/orq|*/herdr/plugins/*/bin/orq)
						ln -s "$link_estavel" "$link_path.tmp.$$" && mv "$link_path.tmp.$$" "$link_path"
						;;
				esac
			fi
		fi
	fi
fi
