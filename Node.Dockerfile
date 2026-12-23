FROM tailscale/tailscale@sha256:72c1e19e0aedca96b8533bbb0b4368564410ff20b17e53b804eb6c1f04a31be4
RUN test "$(id -u guest)" = 405 && mkdir -p /state /var/run/tailscale && chown guest /state /var/run/tailscale
USER guest
ENV HOME=/tmp
ENTRYPOINT ["tailscaled", "--tun=userspace-networking", "--statedir=/state"]
