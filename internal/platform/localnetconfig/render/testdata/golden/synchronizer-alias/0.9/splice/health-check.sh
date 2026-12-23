#!/bin/bash
set -eou pipefail

bash /app/health-check.sh
wget --no-verbose --tries=1 --spider "http://localhost:20103/api/validator/readyz"
wget --no-verbose --tries=1 --spider "http://localhost:20203/api/validator/readyz"
