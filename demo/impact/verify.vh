module verification;
    reg [3:0] a, b;
    wire [`RESULT_BITS-1:0] result = `RESULT;
    integer x, y, expected, checked = 0;

    initial begin
        for (x = 0; x < 16; x = x + 1)
            for (y = 0; y < 16; y = y + 1) begin
                a = x[3:0];
                b = y[3:0];
                expected = `REFERENCE;
                #1;
                if (result !== expected)
                    $fatal(1, "a=%0d b=%0d got=%0d expected=%0d", a, b, result, expected);
                checked = checked + 1;
            end
        $display("PASS: %0d vectors", checked);
    end
endmodule
