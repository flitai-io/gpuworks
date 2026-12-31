package cli

import (
	"fmt"
	"io"
)

func usageTo(w io.Writer, extra []Command) {
	fmt.Fprintln(w, `gpuworks — GPU cluster control plane

usage:
  gpuworks serve [--config server.yaml] [--addr :8800] [--data ./data]
                 [--trusted-proxies CIDRS] [--proxy-protocol-from CIDRS]
                 [--log-file PATH] [--log-max-size 10MB] [--log-keep 20]
                 [--log-level info] [--stall-report-after 3s] [--supervise]
  gpuworks reset-password [--user admin] [--password NEW_PASSWORD] [--data DIR] [--db PATH]
  gpuworks admin-session [--user admin] [--data DIR]
  gpuworks community export --server URL --copy-id ID --token-file PATH --out PATH
  gpuworks migrate [--data ./data] [--db PATH]
  gpuworks snapshot-sqlite --data DIR --out DIR [--skip-auxiliary] [--json]
  gpuworks support-bundle [--data DIR] [--since 1h | --from T --to T]
                          [--deployments IDS] [--instances UUIDS] [--out PATH]
  gpuworks version`+extraUsage(extra)+`

installation:
`+installUsage+`

public address:
`+exposeUsage+`

plugins:
`+pluginUsage+`

serve reads server.yaml (written by install) when --config names it; a flag
given on the command line overrides the file. Without --config it serves every
function on --addr. Configure the server through server.yaml; environment
variables are not a configuration source and are not recommended. The only one
read is GPUWORKS_ADMIN_PASSWORD (the initial admin password, used once on first
start). Without --config, serve refuses to start when GPUWORKS_ADDR,
GPUWORKS_DATA_DIR or GPUWORKS_TRUSTED_PROXIES is set: a unit written before
server.yaml passes them, and that installation must first be adopted with
"gpuworks install --dir <dir>" run by the binary of a v26.11 or v26.12 package.
With --config they are ignored, with a warning. The log goes to
<data>/logs/gpuworks-server.log (rotated, 10MB x 20) and to stderr.`)
}
