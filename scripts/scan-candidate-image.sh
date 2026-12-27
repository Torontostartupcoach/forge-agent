#!/bin/sh
# Run on clean release/CI runners, using a checksum-pinned Trivy binary.
set -eu
[ "$#" -eq 2 ] || { echo "usage: $0 <image> <report directory>" >&2; exit 2; }
image=$1
report=$2
mkdir -p "$report"
trivy_version=0.77.0
case "$(uname -m)" in
    x86_64) asset=trivy_0.77.0_Linux-64bit.tar.gz; checksum=c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6 ;;
    aarch64|arm64) asset=trivy_0.77.0_Linux-ARM64.tar.gz; checksum=fd74c0251b136a68532f1cdbe38c3a52c2da1b4f11b0b81f643babfbc36ca595 ;;
    *) echo 'unsupported scanner architecture' >&2; exit 1 ;;
esac
scanner_dir=${RUNNER_TEMP:-/tmp}/forge-trivy-$trivy_version
mkdir -p "$scanner_dir"
if [ ! -x "$scanner_dir/trivy" ]; then
    curl --fail --silent --show-error --location --retry 3 --proto '=https' --proto-redir '=https' "https://github.com/aquasecurity/trivy/releases/download/v$trivy_version/$asset" -o "$scanner_dir/$asset"
    printf '%s  %s\n' "$checksum" "$scanner_dir/$asset" | sha256sum -c -
    tar -xzf "$scanner_dir/$asset" -C "$scanner_dir" trivy
fi
"$scanner_dir/trivy" --version > "$report/scanner-version.txt"
"$scanner_dir/trivy" image --image-src docker --scanners vuln,secret,license --license-full --format json --output "$report/image-scan.json" --timeout 10m "$image"
"$scanner_dir/trivy" image --image-src docker --format cyclonedx --output "$report/sbom.cdx.json" --timeout 10m "$image"
python3 - "$report/image-scan.json" "$report/scan-summary.json" <<'PY'
import json,sys
from collections import Counter
from pathlib import Path
scan=json.loads(Path(sys.argv[1]).read_text());vulns=[];secrets=[];licenses=[]
for result in scan.get('Results',[]):
    vulns.extend(result.get('Vulnerabilities') or []);secrets.extend(result.get('Secrets') or []);licenses.extend(result.get('Licenses') or [])
fixable=[{'id':v.get('VulnerabilityID'),'package':v.get('PkgName'),'severity':v.get('Severity'),'fixed':v.get('FixedVersion')} for v in vulns if v.get('Severity') in ('HIGH','CRITICAL') and v.get('FixedVersion')]
summary={'vulnerabilities_by_severity':dict(Counter(v.get('Severity','UNKNOWN') for v in vulns)),'fixable_high_critical':fixable,'secret_findings':len(secrets),'license_findings':dict(Counter(item.get('Name','UNKNOWN') for item in licenses))}
Path(sys.argv[2]).write_text(json.dumps(summary,indent=2)+'\n')
print(json.dumps(summary))
if fixable or secrets: raise SystemExit('release gate: fixable high/critical vulnerabilities or secret findings')
PY
