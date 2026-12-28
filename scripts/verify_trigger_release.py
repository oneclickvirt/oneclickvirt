"""Resolve an automatic publication to its triggering controller build."""
import json
import os
from pathlib import Path
import re
import subprocess


def resolve(directory, trigger, get):
    sha = (directory / 'release-commit').read_text().strip()
    tag = (directory / 'release-tag').read_text().strip()
    if not re.fullmatch(r'[0-9a-f]{40}', sha) or not re.fullmatch(r'v[0-9]{8}-[0-9]{6}', tag):
        raise ValueError('Invalid release source artifact')
    ref = get('git/ref/tags/' + tag)['object']
    if ref['type'] != 'commit' or ref['sha'] != sha:
        raise ValueError('Release tag does not point at the built commit')
    # prepare-release can add a single generated version commit.
    if sha != trigger:
        parents = get('commits/' + sha)['parents']
        if [p['sha'] for p in parents] != [trigger]:
            raise ValueError('Release source does not follow the triggering commit')
    return tag, sha


if __name__ == '__main__':
    event = json.loads(Path(os.environ['GITHUB_EVENT_PATH']).read_text())['workflow_run']
    repo = os.environ['GITHUB_REPOSITORY']
    if event['head_repository']['full_name'] != repo or event['event'] not in ('push', 'workflow_dispatch'):
        raise ValueError('Unexpected controller build source')

    def github(path):
        return json.loads(subprocess.check_output(['gh', 'api', 'repos/' + repo + '/' + path]))

    tag, sha = resolve(Path(os.environ['RUNNER_TEMP']) / 'release-source', event['head_sha'], github)
    with open(os.environ['GITHUB_OUTPUT'], 'a') as output:
        print('tag=' + tag, file=output)
        print('commit=' + sha, file=output)
