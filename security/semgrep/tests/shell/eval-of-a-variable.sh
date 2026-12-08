#!/usr/bin/env bash

cmd="$1"
# ruleid: shell-eval-of-a-variable
eval "$cmd"
# ruleid: shell-eval-of-a-variable
eval "ls $cmd"
# ok: shell-eval-of-a-variable
eval 'set -- a b'
# ok: shell-eval-of-a-variable
"$cmd"
