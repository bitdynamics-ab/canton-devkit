#!/bin/bash
set -eou pipefail

bash /app/health-check.sh
wget -Y off -q --tries=1 --timeout=5 -O /dev/null "http://127.0.0.1:20100/health/ready"
wget -Y off -q --tries=1 --timeout=5 -O /dev/null "http://127.0.0.1:20200/health/ready"
