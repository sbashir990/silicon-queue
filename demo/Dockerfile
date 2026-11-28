FROM alpine:3.22
RUN apk add --no-cache iverilog
WORKDIR /verification
COPY alu.v alu_tb.v ./
RUN iverilog -g2012 -s alu_tb -o alu.vvp alu.v alu_tb.v
USER 65532:65532
ENTRYPOINT ["vvp", "/verification/alu.vvp"]
