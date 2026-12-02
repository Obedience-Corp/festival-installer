FROM golang:1.26-bookworm AS bash32
RUN apt-get update && apt-get install -y --no-install-recommends bison \
    && rm -rf /var/lib/apt/lists/*
RUN mkdir /src \
    && curl -fsSL -o /src/bash-3.2.57.tar.gz https://ftp.gnu.org/gnu/bash/bash-3.2.57.tar.gz \
    && echo "3fa9daf85ebf35068f090ce51283ddeeb3c75eb5bc70b1a4a7cb05868bfe06a4  /src/bash-3.2.57.tar.gz" | sha256sum -c - \
    && cd /src && tar xzf bash-3.2.57.tar.gz && cd bash-3.2.57 \
    && CFLAGS="-std=gnu89 -w" ./configure --build="$(uname -m)-unknown-linux-gnu" --prefix=/opt/bash32 --without-bash-malloc --disable-nls >/dev/null \
    && make -j4 >/dev/null 2>&1 && make install >/dev/null 2>&1 \
    && test "$(/opt/bash32/bin/bash -c 'echo $BASH_VERSION')" = "3.2.57(2)-release"

FROM golang:1.26-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends dash zsh fish procps \
    && rm -rf /var/lib/apt/lists/*
COPY --from=bash32 /opt/bash32 /opt/bash32
RUN ln -sf /opt/bash32/bin/bash /usr/bin/bash && ln -sf /opt/bash32/bin/bash /bin/bash \
    && test "$(/usr/bin/bash -c 'echo $BASH_VERSION')" = "3.2.57(2)-release"
