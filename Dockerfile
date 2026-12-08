FROM gcr.io/distroless/static-debian13:nonroot

ARG TARGETPLATFORM

COPY $TARGETPLATFORM/postiche /usr/local/bin/postiche

ENV POSTICHE_STORE_PATH=/home/nonroot/postiche.db \
    POSTICHE_SMTP_ADDRESS=0.0.0.0:2525 \
    POSTICHE_IMAP_ADDRESS=0.0.0.0:1143 \
    POSTICHE_API_ADDRESS=0.0.0.0:8025

WORKDIR /home/nonroot

EXPOSE 2525 1143 8025

ENTRYPOINT ["/usr/local/bin/postiche"]

CMD ["serve"]
