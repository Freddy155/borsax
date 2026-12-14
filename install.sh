#!/bin/sh
# Install the headless BorsaX API server as a background service (systemd on Linux).
set -eu

root=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
mode=user
remove=0
dry=0

for arg in "$@"; do
	case "$arg" in
	--system) mode=system ;;
	--user) mode=user ;;
	--uninstall) remove=1 ;;
	--dry-run) dry=1 ;;
	-h|--help)
		echo "usage: ./install.sh [--system|--user] [--uninstall] [--dry-run]"
		echo "  default is a user service: systemd --user on Linux"
		echo "  --system installs a boot service (sudo on Linux)"
		exit 0
		;;
	*) echo "unknown argument: $arg" >&2; exit 2 ;;
	esac
done

if [ "$(id -u)" -eq 0 ] && [ "$mode" = user ]; then
	mode=system
fi

os=$(uname -s)
run_user=${SUDO_USER:-$(id -un)}
run_home=$(getent passwd "$run_user" 2>/dev/null | cut -d: -f6 || true)
if [ -z "$run_home" ]; then
	run_home=$HOME
fi

if [ "$mode" = system ]; then
	bin_dir=/usr/local/bin
	env_file=/etc/borsax.env
	unit=/etc/systemd/system/borsax.service
else
	bin_dir=$run_home/.local/bin
	env_file=$run_home/.config/borsax/borsax.env
	unit=$run_home/.config/systemd/user/borsax.service
fi

run() {
	if [ "$dry" -eq 1 ]; then
		printf 'would:'
		printf ' %s' "$@"
		printf '\n'
		return 0
	fi
	"$@"
}

need_go() {
	command -v go >/dev/null 2>&1 || {
		echo "go is required to build the server" >&2
		exit 1
	}
	[ -f "$root/go.mod" ] && [ -d "$root/cmd/borsax" ] || {
		echo "run this from the borsax repo" >&2
		exit 1
	}
}

write_env() {
	if [ -f "$env_file" ]; then
		echo "keeping $env_file"
		return 0
	fi
	run mkdir -p "$(dirname "$env_file")"
	src=$root/.env.example
	if [ -f "$root/.env" ]; then
		src=$root/.env
	fi
	if [ "$dry" -eq 1 ]; then
		echo "would: install env from $src to $env_file"
		return 0
	fi
	# systemd and launchd both source this file. Drop the optional export prefix.
	awk '{ sub(/^[[:space:]]*export[[:space:]]+/, ""); print }' "$src" >"$env_file"
	if ! grep -q '^DATABASE_URL=' "$env_file"; then
		printf '\nDATABASE_URL=postgres://%s@127.0.0.1:5432/borsax?sslmode=disable\n' "$run_user" >>"$env_file"
	fi
	chmod 600 "$env_file"
	if [ "$mode" = system ]; then
		chown "$run_user" "$env_file" 2>/dev/null || true
	fi
}

write_wrapper() {
	run mkdir -p "$bin_dir"
	if [ "$dry" -eq 1 ]; then
		echo "would: write $bin_dir/borsax-service"
		return 0
	fi
	cat >"$bin_dir/borsax-service" <<EOF
#!/bin/sh
set -a
. "$env_file"
set +a
exec "$bin_dir/borsax"
EOF
	chmod 755 "$bin_dir/borsax-service"
}

build_server() {
	need_go
	if [ "$dry" -eq 1 ]; then
		echo "would: CGO_ENABLED=0 go build -o $bin_dir/borsax ./cmd/borsax"
		return 0
	fi
	echo "building server"
	run mkdir -p "$bin_dir"
	(cd "$root" && CGO_ENABLED=0 go build -o "$bin_dir/borsax" ./cmd/borsax)
}

install_systemd() {
	run mkdir -p "$(dirname "$unit")"
	if [ "$dry" -eq 1 ]; then
		echo "would: write $unit and enable borsax ($mode)"
		return 0
	fi
	if [ "$mode" = system ]; then
		wanted=multi-user.target
		user_line="User=$run_user"
	else
		wanted=default.target
		user_line=
	fi
	cat >"$unit" <<EOF
[Unit]
Description=BorsaX market server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
$user_line
ExecStart=$bin_dir/borsax-service
Restart=on-failure
RestartSec=5

[Install]
WantedBy=$wanted
EOF
	if [ "$mode" = system ]; then
		systemctl daemon-reload
		systemctl enable --now borsax.service
		echo "system service borsax is enabled. logs: journalctl -u borsax -f"
	else
		systemctl --user daemon-reload
		systemctl --user enable --now borsax.service
		echo "user service borsax is enabled. logs: journalctl --user -u borsax -f"
		echo "on a headless machine with no login session, run: sudo loginctl enable-linger $run_user"
		echo "or reinstall with: sudo ./install.sh --system"
	fi
}

uninstall_systemd() {
	if [ "$mode" = system ]; then
		systemctl disable --now borsax.service 2>/dev/null || true
		rm -f "$unit"
		systemctl daemon-reload
	else
		systemctl --user disable --now borsax.service 2>/dev/null || true
		rm -f "$unit"
		systemctl --user daemon-reload
	fi
}

if [ "$remove" -eq 1 ]; then
	if [ "$dry" -eq 1 ]; then
		echo "would: stop the service and remove $bin_dir/borsax $bin_dir/borsax-service"
		echo "would: leave $env_file in place"
		exit 0
	fi
	if [ "$os" != Linux ]; then
		echo "uninstall is scripted for Linux only" >&2
		exit 1
	fi
	uninstall_systemd
	rm -f "$bin_dir/borsax" "$bin_dir/borsax-service"
	echo "removed the service and binary. left $env_file"
	exit 0
fi

build_server
write_env
write_wrapper

if [ "$os" != Linux ]; then
	echo "built $bin_dir/borsax"
	echo "service install is Linux-only (systemd). Run $bin_dir/borsax-service manually on $os." >&2
	exit 0
fi

install_systemd

echo "edit $env_file if MUBASHER_USERNAME, MUBASHER_PASSWORD, or DATABASE_URL are empty, then restart the service"
