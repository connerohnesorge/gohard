autoidx 1
attribute \gohard.module "work.counter(rtl)"
attribute \gohard.unit "work counter rtl"
attribute \src "rtl/counter.vhd:5.1-5.18"
attribute \top 1
module \counter
  attribute \src "rtl/counter.vhd:25.14-25.19"
  wire width 4 $add$q_y
  attribute \gohard.path "tb.dut.clk"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/counter.vhd:7.5-7.8"
  wire input 1 \clk
  attribute \gohard.path "tb.dut.count"
  attribute \gohard.type "ieee.std_logic_1164.std_logic_vector(3 downto 0)"
  attribute \src "rtl/counter.vhd:10.5-10.10"
  wire width 4 output 4 \count
  attribute \gohard.path "tb.dut.en"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/counter.vhd:9.5-9.7"
  wire input 3 \en
  attribute \gohard.path "tb.dut.q"
  attribute \init 4'0000
  attribute \src "rtl/counter.vhd:15.3-15.44"
  wire width 4 \q
  attribute \gohard.path "tb.dut.rst_n"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/counter.vhd:8.5-8.10"
  wire input 2 \rst_n
  attribute \gohard.path "tb.dut.p_count"
  attribute \src "rtl/counter.vhd:25.14-25.19"
  cell $add $add$q
    parameter \A_SIGNED 0
    parameter \A_WIDTH 4
    parameter \B_SIGNED 0
    parameter \B_WIDTH 4
    parameter \Y_WIDTH 4
    connect \A \q
    connect \B 4'0001
    connect \Y $add$q_y
  end
  attribute \gohard.init_from "reset"
  attribute \gohard.path "tb.dut.p_count"
  attribute \src "rtl/counter.vhd:25.9-25.19"
  cell $adffe $dff$q
    parameter \ARST_POLARITY 1'0
    parameter \ARST_VALUE 4'0000
    parameter \CLK_POLARITY 1'1
    parameter \EN_POLARITY 1'1
    parameter \WIDTH 4
    connect \ARST \rst_n
    connect \CLK \clk
    connect \D $add$q_y
    connect \EN \en
    connect \Q \q
  end
  connect \count \q
end
