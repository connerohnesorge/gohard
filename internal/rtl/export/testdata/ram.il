autoidx 1
attribute \gohard.module "work.ram(rtl)"
attribute \gohard.unit "work ram rtl"
attribute \src "rtl/ram.vhd:5.1-5.14"
attribute \top 1
module \ram
  attribute \gohard.path "tb.dut.addr"
  attribute \gohard.type "ieee.std_logic_1164.std_logic_vector(3 downto 0)"
  attribute \src "rtl/ram.vhd:9.5-9.9"
  wire width 4 input 3 \addr
  attribute \gohard.path "tb.dut.clk"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/ram.vhd:7.5-7.8"
  wire input 1 \clk
  attribute \gohard.path "tb.dut.din"
  attribute \gohard.type "ieee.std_logic_1164.std_logic_vector(7 downto 0)"
  attribute \src "rtl/ram.vhd:10.5-10.8"
  wire width 8 input 4 \din
  attribute \gohard.path "tb.dut.dout"
  attribute \gohard.type "ieee.std_logic_1164.std_logic_vector(7 downto 0)"
  attribute \src "rtl/ram.vhd:11.5-11.9"
  wire width 8 output 5 \dout
  attribute \gohard.path "tb.dut.we"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/ram.vhd:8.5-8.7"
  wire input 2 \we
  attribute \gohard.path "tb.dut.p_mem"
  attribute \gohard.read0 "rtl/ram.vhd:25.7-25.46"
  attribute \gohard.write0 "rtl/ram.vhd:23.9-23.47"
  attribute \src "rtl/ram.vhd:17.3-17.21"
  cell $mem_v2 \mem
    parameter \ABITS 4
    parameter \INIT 1'x
    parameter \MEMID "\\mem"
    parameter \OFFSET 0
    parameter \RD_ARST_VALUE 8'x
    parameter \RD_CE_OVER_SRST 1'0
    parameter \RD_CLK_ENABLE 1'1
    parameter \RD_CLK_POLARITY 1'1
    parameter \RD_COLLISION_X_MASK 1'0
    parameter \RD_INIT_VALUE 8'x
    parameter \RD_PORTS 1
    parameter \RD_SRST_VALUE 8'x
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
