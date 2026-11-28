module alu_tb;
    reg [3:0] a, b;
    reg [1:0] op;
    wire [4:0] result;
    integer x, y, opcode, expected, checked = 0;

    alu dut(.a(a), .b(b), .op(op), .result(result));

    integer selected = -1;

    initial begin
        if ($value$plusargs("opcode=%d", selected) && (selected < 0 || selected > 3))
            $fatal(1, "opcode must be 0 through 3");
        for (opcode = 0; opcode < 4; opcode = opcode + 1)
            if (selected == -1 || selected == opcode)
                for (x = 0; x < 16; x = x + 1)
                    for (y = 0; y < 16; y = y + 1) begin
                        a = x[3:0];
                        b = y[3:0];
                        op = opcode[1:0];
                        case (opcode)
                            0: expected = x + y;
                            1: expected = x ^ y;
                            2: expected = x & y;
                            3: expected = x < y;
                        endcase
                        #1;
                        if (result !== expected[4:0])
                            $fatal(1, "op=%0d a=%0d b=%0d got=%0d expected=%0d", opcode, x, y, result, expected);
                        checked = checked + 1;
                    end
        $display("PASS: verified %0d ALU vectors", checked);
        $finish;
    end
endmodule
