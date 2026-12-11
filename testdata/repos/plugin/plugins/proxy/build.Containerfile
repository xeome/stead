FROM {{pin (printf "docker.io/library/nginx:%s" .settings.version)}} AS proxy
RUN nginx -V 2>/build-info
