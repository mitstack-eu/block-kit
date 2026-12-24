#!/usr/bin/env bash
# engine-in-user-namespace.sh — starts a Docker engine inside a user namespace, in a container of the machine's own engine, and returns once it answers.
#
# Usage: scripts/engine-in-user-namespace.sh <container>
#        docker exec -i <container> docker -H unix:///engine.sock <docker arguments>
#        docker rm -f -v <container>
#
# A CI job can run on an engine that is itself inside a user namespace, where the
# kernel refuses what only the machine's own namespace may do. This one lets a
# test prove itself there on a machine whose own engine is an ordinary one. Its
# root keeps the machine's id 0, where a CI job's root is often another id.
set -euo pipefail

IMAGE=docker:29.4.1-dind-rootless@sha256:b195ea3784d101abfe1ac68a47f95bcde74bb7ea4e4e8d277d29bc2661a6ae0e

[ $# -eq 1 ] || { echo "usage: scripts/engine-in-user-namespace.sh <container>" >&2; exit 2; }
container=$1

# The engine gets a cgroup of its own beside the container shell's, since a
# cgroup hands its controllers on only while it holds no process. Its ids and its
# network link can be set only from outside its namespaces, so it names itself
# through /started and waits on /prepared.
docker run -d --privileged --cgroupns=private --user root --env DOCKER_TLS_CERTDIR= --name "$container" --entrypoint sh "$IMAGE" -euc '
mkdir /sys/fs/cgroup/outside /sys/fs/cgroup/engine
echo $$ >/sys/fs/cgroup/outside/cgroup.procs
for c in $(cat /sys/fs/cgroup/cgroup.controllers); do echo "+$c" >/sys/fs/cgroup/cgroup.subtree_control; done
mkfifo /started /prepared
unshare -U -m -p -n -i -f sh -euc "
  read -r pid _ </proc/self/stat
  echo \$pid >/started
  read -r _ </prepared
  mount -t proc proc /proc
  mount --bind /sys/fs/cgroup/engine /sys/fs/cgroup
  mount -t tmpfs tmpfs /run
  exec dockerd-entrypoint.sh dockerd --host=unix:///engine.sock" &
engine=$(timeout 30 cat /started) || { echo "the user namespace did not start" >&2; exit 1; }
echo "$engine" >/sys/fs/cgroup/engine/cgroup.procs
echo "0 0 65536" >"/proc/$engine/uid_map"
echo "0 0 65536" >"/proc/$engine/gid_map"
ip link add outside type veth peer name eth0 netns "$engine"
ip link set outside mtu "$(cat /sys/class/net/eth0/mtu)" up
ip addr add 10.213.0.1/24 dev outside
nsenter -t "$engine" -n sh -euc "
  ip link set lo up
  ip link set eth0 mtu $(cat /sys/class/net/eth0/mtu) up
  ip addr add 10.213.0.2/24 dev eth0
  ip route add default via 10.213.0.1"
[ "$(cat /proc/sys/net/ipv4/ip_forward)" = 1 ] || echo 1 >/proc/sys/net/ipv4/ip_forward
iptables -t nat -A POSTROUTING -s 10.213.0.2 -j MASQUERADE
echo >/prepared
wait $!' >/dev/null

if ! grep -q "API listen on /engine.sock" < <(timeout 120 docker logs --follow "$container" 2>&1); then
  docker logs --tail 40 "$container" >&2 || true
  echo "engine-in-user-namespace.sh: the engine in $container stopped, or did not answer within two minutes" >&2
  exit 1
fi
