# Concourse Readers-Writer (RW) Lock

Implement a readers-writer lock for use in Concourse pipelines.

Inspired by https://github.com/concourse/pool-resource.

## Usage in pipelines

Define the resource type:

```yaml
- name: rwlock
  type: registry-image
  source:
    aws_access_key_id: ((ecr_aws_key))
    aws_secret_access_key: ((ecr_aws_secret))
    repository: concourse-rwlock-resource
    aws_region: us-gov-west-1
    tag: latest
```

Create a lock resource:

```yaml
- name: concourse-lock
  type: rwlock
  source:
    uri: git@github.com:cloud-gov/concourse-locks.git
    branch: concourse
    path: "rw"
    private_key: ((cg-ci-bot-sshkey.private_key))
    git_user_name: "cg-ci-bot"
    git_user_email: "no-reply@cloud.gov"
    # optional:
    depth: 1 # shallow clone
```

Use the lock resource in a job:

```yaml
# Acquire a reader lock
- put: concourse-lock
  params:
    action: "acquire"
    mode: "read"
    lock: "my-lock" # which lock do you want to acquire?
    # Optional below:
    id: "reader-$(build-id)" # generated if omitted
    timeout: "15m" # default 10m
    poll_interval: "3s" # default 2s

# Acquire a writer lock
- put: concourse-lock
  params:
    action: "acquire"
    mode: "write"
    lock: "my-lock" # which lock do you want to acquire?
    # Optional below:
    id: "writer-$(build-id)" # generated if omitted
    timeout: "30m" # default 10m
    poll_interval: "3s" # default 2s

# Release (read or write)
- put: concourse-lock
  params:
    action: "release"
    mode: "read" | "write"
    lock: "my-lock" # which lock do you want to release?
    # Optional below:
    id: "reader-$(build-id)" | "writer-$(build-id)" # generated if omitted
```
