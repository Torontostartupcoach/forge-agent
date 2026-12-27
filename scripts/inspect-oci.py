#!/usr/bin/env python3
"""Verify a single-platform OCI archive's digest-addressed manifests and layers."""
import argparse
import hashlib
import json
from pathlib import Path
import tarfile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('archive', type=Path)
parser.add_argument('--architecture', required=True)
parser.add_argument('--revision', required=True)
parser.add_argument('--version', required=True)
parser.add_argument('--output', type=Path, required=True)
args = parser.parse_args()


def verify(tar, descriptor, parse=False):
    digest = descriptor['digest']
    algorithm, value = digest.split(':', 1)
    if algorithm != 'sha256' or len(value) != 64:
        raise ValueError('unexpected OCI digest')
    member = tar.getmember('blobs/sha256/' + value)
    if not member.isfile() or member.size != descriptor['size']:
        raise ValueError('OCI blob size mismatch')
    file = tar.extractfile(member)
    assert file is not None
    if parse:
        content = file.read()
        actual = hashlib.sha256(content).hexdigest()
    else:
        hasher = hashlib.sha256()
        for chunk in iter(lambda: file.read(1024 * 1024), b''):
            hasher.update(chunk)
        actual = hasher.hexdigest()
    if actual != value:
        raise ValueError('OCI blob digest mismatch')
    return json.loads(content) if parse else None


with tarfile.open(args.archive, 'r:*') as tar:
    index = json.load(tar.extractfile('index.json'))
    descriptors = index['manifests']
    if len(descriptors) != 1:
        raise ValueError('expected a single-platform candidate manifest')
    descriptor = descriptors[0]
    manifest = verify(tar, descriptor, True)
    config = verify(tar, manifest['config'], True)
    labels = config['config'].get('Labels', {})
    if config['architecture'] != args.architecture or config['os'] != 'linux':
        raise ValueError('unexpected image platform')
    if labels.get('org.opencontainers.image.revision') != args.revision or labels.get('org.opencontainers.image.version') != args.version:
        raise ValueError('candidate revision or version label mismatch')
    if config['config'].get('User') != '10001:10001':
        raise ValueError('candidate image is not unprivileged')
    for layer in manifest['layers']:
        verify(tar, layer)
    receipt = {'manifest_digest': descriptor['digest'], 'config_digest': manifest['config']['digest'], 'platform': 'linux/'+args.architecture,
               'version': args.version, 'revision': args.revision, 'user': config['config']['User'], 'layers': manifest['layers'],
               'image_labels': labels, 'archive_bytes': args.archive.stat().st_size}
    args.output.write_text(json.dumps(receipt, indent=2) + '\n')
    print(json.dumps({'platform': receipt['platform'], 'manifest_digest': receipt['manifest_digest'], 'config_digest': receipt['config_digest']}))
