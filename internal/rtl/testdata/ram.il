autoidx 1
module \ram
  wire input 1 \clk
  wire input 2 \we
  wire width 4 input 3 \addr
  wire width 8 input 4 \din
  wire width 8 output 5 \dout
  attribute \src "rtl/ram.vhd:18.10-18.28"
  cell $mem_v2 \mem
    parameter \ABITS 4
    parameter \INIT 128'x
    parameter \MEMID "\\mem"
    parameter \OFFSET 0
    parameter \RD_ARST_VALUE 8'00000000
    parameter \RD_CE_OVER_SRST 1'0
    parameter \RD_CLK_ENABLE 1'1
    parameter \RD_CLK_POLARITY 1'1
    parameter \RD_COLLISION_X_MASK 1'0
    parameter \RD_INIT_VALUE 8'xxxxxxxx
    parameter \RD_PORTS 1
    parameter \RD_SRST_VALUE 8'00000000
    parameter \RD_TRANSPARENCY_MASK 1'0
    parameter \RD_WIDE_CONTINUATION 1'0
    parameter \SIZE 16
    parameter \WIDTH 8
    parameter \WR_CLK_ENABLE 1'1
    parameter \WR_CLK_POLARITY 1'1
    parameter \WR_PORTS 1
    parameter \WR_PRIORITY_MASK 1'0
    parameter \WR_WIDE_CONTINUATION 1'0
    connect \RD_ADDR \addr
    connect \RD_ARST 1'0
    connect \RD_CLK \clk
    connect \RD_DATA \dout
    connect \RD_EN 1'1
    connect \RD_SRST 1'0
    connect \WR_ADDR \addr
    connect \WR_CLK \clk
    connect \WR_DATA \din
    connect \WR_EN { \we \we \we \we \we \we \we \we }
  end
end
