FROM qmcgaw/gluetun@sha256:6de0e8b9654e44b83eb74b78777b5d8acd05d157362bdd990086745a7412a468
RUN apk add --no-cache nftables
COPY gateway /gateway
ENTRYPOINT ["/gateway"]
CMD ["/gluetun-entrypoint"]
