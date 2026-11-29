#!/usr/bin/env python3
"""Apply the fixed Cube release's public settings for an 8 GiB execution VM."""
import argparse
import os
from pathlib import Path
import yaml
from common import owned_guest

ROOT = Path('/opt/cloud-agent-offline')


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('component', choices=['CubeMaster', 'CubeTemplateCenter'])
    args = p.parse_args()
    owned_guest(ROOT)
    path = Path('/usr/local/services/cubetoolbox') / args.component / 'conf.yaml'
    original = path.read_bytes()
    value = yaml.safe_load(original)
    db = value['instance_db_config']
    # Both services acquire a shared migration lock. Five-second SQL deadlines
    # repeatedly abort cold initialization on a nested VM; keep bounded 60s
    # deadlines for the local database, matching the verified deployment.
    for key in ('conn_timeout', 'read_timeout', 'write_timeout'):
        if key not in db:
            raise RuntimeError('unsupported Cube database configuration schema')
        db[key] = 60
    if args.component == 'CubeMaster':
        scheduler = value['scheduler']
        if not isinstance(scheduler, dict):
            raise RuntimeError('unsupported Cube scheduler configuration schema')
        scheduler['node_max_mem_reserved_in_mb'] = 1024
    backup = ROOT / (args.component + '-original-conf.yaml')
    if not backup.exists():
        fd = os.open(backup, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, 'wb') as output:
            output.write(original)
    data = yaml.safe_dump(value, sort_keys=False).encode()
    if data != original:
        temporary = path.with_suffix('.offline.tmp')
        fd = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, 'wb') as output:
            output.write(data)
            output.flush()
            os.fsync(output.fileno())
        os.replace(temporary, path)


if __name__ == '__main__':
    main()
