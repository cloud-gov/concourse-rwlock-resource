ARG base_image

FROM ${base_image}

RUN apt-get update && apt-get -y upgrade
RUN apt-get -qq -y install --no-install-recommends bash git openssh-client jq coreutils

# Concourse resource interface
RUN mkdir -p /opt/resource
COPY assets/check /opt/resource/check
COPY assets/in    /opt/resource/in
COPY assets/out   /opt/resource/out
RUN chmod +x /opt/resource/*

# helpful default envs
ENV GIT_SSH_COMMAND="ssh -o StrictHostKeyChecking=no"
