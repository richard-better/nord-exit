FROM tailscale/tailscale@sha256:72c1e19e0aedca96b8533bbb0b4368564410ff20b17e53b804eb6c1f04a31be4
RUN apk add --no-cache nftables iproute2
COPY start routes /usr/local/bin/
ENTRYPOINT ["start"]
CMD ["tailscaled", "--tun=tailscale0", "--statedir=/state"]
