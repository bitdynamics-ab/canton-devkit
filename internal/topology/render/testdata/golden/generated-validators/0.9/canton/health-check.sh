#!/bin/bash
set -eou pipefail

bash /app/health-check.sh
grpc-health-probe -addr="localhost:20161"
grpc-health-probe -addr="localhost:20261"
