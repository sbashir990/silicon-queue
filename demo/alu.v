module alu (
    input wire [3:0] a, b,
    input wire [1:0] op,
    output reg [4:0] result
);
    always @* begin
        case (op)
            2'd0: result = {1'b0, a} + {1'b0, b};
            2'd1: result = {1'b0, a ^ b};
            2'd2: result = {1'b0, a & b};
            2'd3: result = {4'b0, (a < b)};
            default: result = 5'bxxxxx;
        endcase
    end
endmodule
