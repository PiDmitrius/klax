# The browsers, and the fonts by which the checks measure text.
FROM mcr.microsoft.com/playwright:v1.60.0-noble
RUN apt-get update && apt-get install -y --no-install-recommends fonts-noto-core fonts-dejavu-core && rm -rf /var/lib/apt/lists/*
RUN printf '%s\n' '<fontconfig>' \
  '<alias binding="strong"><family>system-ui</family><prefer><family>Noto Sans</family></prefer></alias>' \
  '<alias binding="strong"><family>sans-serif</family><prefer><family>Noto Sans</family></prefer></alias>' \
  '<alias binding="strong"><family>monospace</family><prefer><family>DejaVu Sans Mono</family></prefer></alias>' \
  '</fontconfig>' > /etc/fonts/conf.d/00-klax.conf && fc-cache -f
WORKDIR /e2e
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
