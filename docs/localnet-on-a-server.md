# Run a LocalNet on a server

A LocalNet needs more memory than many laptops can spare. This page runs one on
a rented Linux server, and uses it from your own computer over SSH. DevKit runs
on the server, and nothing but SSH is reachable from the internet.

## What you need

- A server with **x86-64**, 16 GB of memory and 20 GB of free disk. That is
  enough for the example on this page. For a larger file, see what
  `canton-devkit localnet config plan localnet.yaml` recommends. There is no
  DevKit release for Linux on Arm yet, so do not pick an Arm server.
- An SSH login with a key, as `root` or as a user with `sudo`. The steps were
  tested on Ubuntu 24.04.
- A DevKit release newer than v0.19.3 on the server. Step 1 installs the latest
  one.

The examples use the address `203.0.113.10` and the user `deploy`. Replace both
with your own.

## 1. Prepare the server

Log in, then install Docker and DevKit:

```bash
ssh deploy@203.0.113.10
curl -fsSL https://get.docker.com | sudo sh
sudo usermod -aG docker "$USER"
curl -fsSL https://raw.githubusercontent.com/bitdynamics-ab/canton-devkit/main/install.sh | sudo env INSTALL_DIR=/usr/local/bin sh
exit
```

Log in again, so that your user can use Docker, and check the server:

```bash
ssh deploy@203.0.113.10
canton-devkit localnet doctor
```

If you use a firewall, only SSH has to be open. The ports of a LocalNet listen
on `127.0.0.1` of the server.

## 2. Start the LocalNet

Copy your [config file](localnet-config.md) to the server. This example is in
the DevKit repository. It has two validators and a dedicated synchronizer:

```bash
curl -fsSLO https://raw.githubusercontent.com/bitdynamics-ab/canton-devkit/main/examples/localnet/server/localnet.yaml
canton-devkit localnet up -f localnet.yaml
```

The first start also downloads about 4 GB of images. `up` exits with 0 when
everything in the file is in place. If your connection may drop, run it in
`tmux`.

Your own file must not have a `remote` block. `up` does not support it yet and
refuses the file. If your file has `packages`, copy the DARs too, or install
`dpm` on the server to build the projects there.

## 3. Connect from your computer

For the example, one port is enough: `basePort` + 2, which is 20002. It serves
the APIs of `bank` and `exchange` and the web UIs of the Super Validator.
Forward it, and leave this running:

```bash
ssh -N -L 20002:127.0.0.1:20002 deploy@203.0.113.10
```

If your own file has `app-user` or `app-provider`, add an `-L` for their
[ports](localnet-config.md#ports) too. Set a `basePort` in the file, because
DevKit picks random ports without one.

In another terminal on your computer, load the addresses and tokens from the
server, and call the ledger of `bank`. On Windows, use WSL or Git Bash:

```bash
eval "$(ssh deploy@203.0.113.10 canton-devkit localnet env dev)"
curl -H "Authorization: Bearer $CANTON_BANK_JWT" \
  "$CANTON_BANK_JSON_LEDGER_API_URL/v2/state/connected-synchronizers"
```

The answer lists `global` and `settlement`. The wallet of the Super Validator is
at <http://wallet.sv.dev.localhost:20002>, with the user name `super-validator`.

The addresses end in `.localhost`. Browsers and `curl` send them to your own
computer. If another program cannot find them, forward the port of that API
instead and use `localhost`. For example, the JSON API of `bank` is on 20175.
`canton-devkit localnet validators dev` on the server lists all ports.

**Do not open these ports to the internet.** The tokens of a LocalNet are signed
with a publicly known secret, so anyone who can reach the ports controls the
LocalNet. For the same reason, do not keep real keys or data in it.

## 4. Stop or remove it

On the server:

```bash
canton-devkit localnet down dev     # keeps the ledger data
canton-devkit localnet up dev       # starts it again
canton-devkit localnet remove dev   # deletes it with its data
```
