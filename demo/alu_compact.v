// Select the op family before selecting its output. The low four bits share
// the final mux while only arithmetic operations can drive the carry bit.
module alu_compact (
    input wire [3:0] a, b,
    input wire [1:0] op,
    output wire [4:0] result
);
    wire [4:0] sum = {1'b0, a} + {1'b0, b};
    wire [3:0] arithmetic = op[0] ? a ^ b : sum[3:0];
    wire [3:0] logical = op[0] ? {3'b0, a < b} : a & b;
    assign result = {sum[4] & (op == 2'd0), op[1] ? logical : arithmetic};
endmodule
