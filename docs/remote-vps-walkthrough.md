# Run a LocalNet on a remote Linux host

A LocalNet needs more memory than many laptops can spare. This
walkthrough starts a topology file on a Linux server and uses it from
your machine through an SSH tunnel. DevKit publishes every port of the
instance on the server's `127.0.0.1`, so the tunnel is the only way in.

Commands run in two places, and each step says which: **your machine**
and **the host**. The examples use the host `203.0.113.10` and the user
`deploy`, as in
[`examples/remote/localnet.yaml`](../examples/remote/localnet.yaml);
replace them with your own.

For the commands themselves, see
[Canton LocalNet lifecycle](localnet-lifecycle.md): topology files,
`topology apply`, `tunnel-plan` and teardown are described there.

## What you need

- A Linux server on x86_64 (amd64). DevKit's Linux builds are amd64
  only. The steps below are for Ubuntu; Docker supports Ubuntu 22.04,
  24.04 and 26.04 LTS and 26.10, 64-bit.
- Enough memory for your topology. `topology plan` prints what Docker
  needs (step 1). On Linux, Docker uses the host's memory directly, so
  leave room for the operating system on top of the recommended amount.
- Disk space: the Splice 0.10.2 images take about 5.6 GB, and `up`
  checks for 10 GB of free disk each time it starts an instance, so keep
  at least 16 GB free for DevKit.
- SSH access to the host with a key, as a user that can run `sudo`.
- On your machine: an SSH client, and DevKit to check the file.

## 1. Write the topology file (your machine)

Start from [`examples/remote/localnet.yaml`](../examples/remote/localnet.yaml):

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/bitdynamics-ab/canton-devkit/main/schema/localnet.v1.schema.json
version: 1
name: vps
spliceVersion: 0.10.2
remote:
  host: 203.0.113.10
  user: deploy
validators:
  - name: alpha
    parties:
      - hint: alice
        amulets: "100"
    users:
      - id: alice-app
        primaryParty: alice
        rights: [CanActAs]
```

The `remote` block names the host the file is meant for: `host` and
`user` are required, `port` defaults to 22, and `identityFile` is the
private key ssh should use. `up` refuses a file with a `remote` block
unless you pass `--ignore-remote` on the host itself (step 3), and
`tunnel-plan` builds its ssh command from the block.

Check the file and see what it needs:

```bash
canton-devkit localnet topology plan localnet.yaml
```

The plan shows the memory Docker needs: for the example file at least
7.4 GB, 11.4 GB recommended, so a host with 16 GB of memory leaves room
for the operating system. The plan also warns that `up` runs a LocalNet
on this machine only, not on `203.0.113.10`. That warning is expected
here.

## 2. Prepare the host

Log in to the host:

```bash
ssh deploy@203.0.113.10
```

### Install Docker Engine

These are the steps of Docker's
[Install Docker Engine on Ubuntu](https://docs.docker.com/engine/install/ubuntu/)
page, using Docker's apt repository:

```bash
sudo apt update
sudo apt install ca-certificates curl
sudo install -m 0755 -d /etc/apt/keyrings
sudo curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
sudo chmod a+r /etc/apt/keyrings/docker.asc

sudo tee /etc/apt/sources.list.d/docker.sources <<EOF
Types: deb
URIs: https://download.docker.com/linux/ubuntu
Suites: $(. /etc/os-release && echo "${UBUNTU_CODENAME:-$VERSION_CODENAME}")
Components: stable
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/docker.asc
EOF

sudo apt update
sudo apt install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
sudo docker run hello-world
```

DevKit runs `docker` as your user, so add your user to the `docker`
group, as Docker's
[post-installation steps](https://docs.docker.com/engine/install/linux-postinstall/)
describe:

```bash
getent group docker || sudo groupadd docker
sudo usermod -aG docker $USER
```

The `docker` group grants root-level privileges, so use a host that runs
nothing else you care about.

### Install DevKit

Install a pinned release with the installer from
[Installation & Getting Started](getting-started.md). Replace
`<version>` with a release number without the leading `v`; use the
release you run on your machine.

```bash
curl -fsSL https://raw.githubusercontent.com/bitdynamics-ab/canton-devkit/main/install.sh | VERSION=<version> sh
```

The installer verifies the archive's SHA-256 checksum and installs
`canton-devkit` to `~/.local/bin`. Log out and log in again: the new
session picks up the `docker` group, and Ubuntu's `~/.profile` adds
`~/.local/bin` to `PATH` once the directory exists. Then check the host:

```bash
docker run hello-world
canton-devkit localnet --help | grep tunnel-plan
canton-devkit localnet doctor --version 0.10.2
```

The `grep` prints nothing on a release without `tunnel-plan`; install a
newer one. `doctor` runs the checks `up` runs before it starts an
instance: Docker, Compose, disk and memory.

### Allow only SSH through the firewall

```bash
sudo ufw allow OpenSSH
sudo ufw enable
sudo ufw status
```

Docker's published ports bypass ufw rules, so ufw alone would not protect
a port that Docker publishes on every interface. DevKit publishes each
port of an instance on `127.0.0.1` only, so the instance cannot be reached
from the network, with or without ufw.

## 3. Start the topology (host)

Copy the file to the host, from your machine:

```bash
scp localnet.yaml deploy@203.0.113.10:
```

Start it on the host. `--ignore-remote` tells `up` that this machine is
the host the `remote` block names:

```bash
canton-devkit localnet up -f localnet.yaml --ignore-remote
```

`up` warns that it ignores the remote block, names the instance `vps`
after the file, and downloads the Splice LocalNet bundle and images on
the first run. When the services are healthy it allocates `alice` on
`alpha`, creates the user `alice-app` and onboards its wallet, taps
Amulet until `alice` holds 100, and verifies the instance against the
file. The instance keeps the choice: `start`, a later `up` and
`topology apply` use the file without `--ignore-remote`.

To check the instance again later:

```bash
canton-devkit localnet topology verify vps
```

## 4. Open the tunnel

On the host, print the ssh command for the instance:

```bash
canton-devkit localnet tunnel-plan vps
```

The command forwards every port the instance publishes to the same port
on your machine, and takes the login from the file's `remote` block. For
the example file it looks like this; the port numbers depend on the
instance:

```text
ssh -N \
  -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:55001:127.0.0.1:55001 \
  -L 127.0.0.1:55002:127.0.0.1:55002 \
  -L 127.0.0.1:55158:127.0.0.1:55158 \
  -L 127.0.0.1:55154:127.0.0.1:55154 \
  -L 127.0.0.1:55160:127.0.0.1:55160 \
  -L 127.0.0.1:55156:127.0.0.1:55156 \
  -L 127.0.0.1:55159:127.0.0.1:55159 \
  -L 127.0.0.1:55155:127.0.0.1:55155 \
  -L 127.0.0.1:55163:127.0.0.1:55163 \
  -L 127.0.0.1:55161:127.0.0.1:55161 \
  -L 127.0.0.1:55157:127.0.0.1:55157 \
  -L 127.0.0.1:55162:127.0.0.1:55162 \
  -L 127.0.0.1:55003:127.0.0.1:55003 \
  deploy@203.0.113.10
```

Run the printed command on your machine and leave it running. It prints
nothing while the tunnel is up. ssh exits if one of the ports is already
in use on your machine (`ExitOnForwardFailure`). The wallet and Splice UI
gateway ports (`app_user_ui`, `app_provider_ui`, `sv_ui`) must keep their
numbers; you can move any other forward to a free local port by changing
the first number of its `-L` argument. `tunnel-plan vps --format json`
lists the forwards and marks the ones that must keep their port.

## 5. Use the instance from your machine

With the tunnel running, the ports that `status` and `env` print on the
host are the same on your machine. Fetch the instance's environment from
the host and call the JSON Ledger API of `alpha`:

```bash
ssh deploy@203.0.113.10 '~/.local/bin/canton-devkit localnet env vps' > vps.env
. ./vps.env
curl -fsS -H "Authorization: Bearer $CANTON_ALPHA_JWT" "http://127.0.0.1:$CANTON_PARTICIPANT_JSON_ALPHA_PORT/v2/version"
```

`curl` prints the participant's version as JSON; for Splice 0.10.2 the
version is `3.7.3`. The full path is needed because a command run over
ssh does not read `~/.profile`. `vps.env` holds the instance's ports, party ids and the
LocalNet's development JWTs; it is meant for this LocalNet only.

The URLs that `canton-devkit localnet status vps` lists on the host, such
as the SV wallet, open on your machine the same way they open for a
LocalNet on your machine.

## 6. Change the topology

Edit `localnet.yaml` on your machine, copy it to the host again, and
apply it there:

```bash
canton-devkit localnet topology apply vps -f localnet.yaml
```

`topology apply` provisions new parties, users, wallets, funding and
packages on the running instance. A change that recreates containers,
such as a new validator, needs
`canton-devkit localnet up vps -f localnet.yaml --apply-restart`; see
[Change a topology instance](localnet-lifecycle.md#change-a-topology-instance-topology-apply).
New nodes publish new ports, so run `tunnel-plan` again and restart the
tunnel after such a change.

## 7. Tear down

Stop the tunnel on your machine with Ctrl-C. Then, on the host, stop the
instance and keep its data:

```bash
canton-devkit localnet down vps
```

or delete its containers, volumes and registry entry:

```bash
canton-devkit localnet remove vps --force
```

Delete the server at your provider when you no longer need it.
