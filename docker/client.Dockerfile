FROM alpine:latest
RUN apk add --no-cache curl openssh-client
CMD ["tail", "-f", "/dev/null"]
