FROM alpine:latest
RUN apk add --no-cache openssh-server openssh-keygen \
    && adduser -D -s /bin/sh labuser \
    && echo 'labuser:reverse-proxy-lab' | chpasswd \
    && printf '%s\n' \
        'Port 22' \
        'PermitRootLogin no' \
        'PasswordAuthentication yes' \
        'AllowUsers labuser' \
        > /etc/ssh/sshd_config

EXPOSE 22
CMD ["/bin/sh", "-c", "ssh-keygen -A && exec /usr/sbin/sshd -D -e"]
