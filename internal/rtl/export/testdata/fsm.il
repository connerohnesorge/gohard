autoidx 1
attribute \gohard.module "work.fsm(rtl)"
attribute \gohard.unit "work fsm rtl"
attribute \src "rtl/fsm.vhd:4.1-4.14"
attribute \top 1
module \fsm
  attribute \src "rtl/fsm.vhd:18.20-18.31"
  wire $eq$busy_y
  attribute \src "rtl/fsm.vhd:31.11-31.22"
  wire $eq$state$2_y
  attribute \src "rtl/fsm.vhd:35.11-35.23"
  wire $eq$state$3_y
  attribute \src "rtl/fsm.vhd:27.11-27.23"
  wire $eq$state_y
  attribute \src "rtl/fsm.vhd:32.13-32.31"
  wire width 2 $mux$state$2_y
  attribute \src "rtl/fsm.vhd:28.13-28.29"
  wire width 2 $mux$state_y
  attribute \src "rtl/fsm.vhd:26.9-26.22"
  wire width 2 $pmux$state_y
  attribute \gohard.path "tb.dut.busy"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/fsm.vhd:10.5-10.9"
  wire output 5 \busy
  attribute \gohard.path "tb.dut.clk"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/fsm.vhd:6.5-6.8"
  wire input 1 \clk
  attribute \gohard.path "tb.dut.go"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/fsm.vhd:8.5-8.7"
  wire input 3 \go
  attribute \gohard.path "tb.dut.rst"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/fsm.vhd:7.5-7.8"
  wire input 2 \rst
  attribute \fsm_encoding "none"
  attribute \gohard.path "tb.dut.state"
  attribute \gohard.type "work.fsm(rtl).state_t"
  attribute \init 2'00
  attribute \src "rtl/fsm.vhd:16.3-16.25"
  wire width 2 \state
  attribute \gohard.path "tb.dut.stop"
  attribute \gohard.type "ieee.std_logic_1164.std_logic"
  attribute \src "rtl/fsm.vhd:9.5-9.9"
  wire input 4 \stop
  attribute \gohard.init_from "reset"
  attribute \gohard.path "tb.dut.p_state"
  attribute \src "rtl/fsm.vhd:24.9-24.22|rtl/fsm.vhd:29.15-29.27|rtl/fsm.vhd:33.15-33.28"
  cell $sdff $dff$state
    parameter \CLK_POLARITY 1'1
    parameter \SRST_POLARITY 1'1
    parameter \SRST_VALUE 2'00
    parameter \WIDTH 2
    connect \CLK \clk
    connect \D $pmux$state_y
    connect \Q \state
    connect \SRST \rst
  end
  attribute \gohard.path "tb.dut"
  attribute \src "rtl/fsm.vhd:18.20-18.31"
  cell $eq $eq$busy
    parameter \A_SIGNED 0
    parameter \A_WIDTH 2
    parameter \B_SIGNED 0
    parameter \B_WIDTH 2
    parameter \Y_WIDTH 1
    connect \A \state
    connect \B 2'01
    connect \Y $eq$busy_y
  end
  attribute \gohard.path "tb.dut.p_state"
  attribute \src "rtl/fsm.vhd:27.11-27.23"
  cell $eq $eq$state
    parameter \A_SIGNED 0
    parameter \A_WIDTH 2
    parameter \B_SIGNED 0
    parameter \B_WIDTH 2
    parameter \Y_WIDTH 1
    connect \A \state
    connect \B 2'00
    connect \Y $eq$state_y
  end
  attribute \gohard.path "tb.dut.p_state"
  attribute \src "rtl/fsm.vhd:31.11-31.22"
  cell $eq $eq$state$2
    parameter \A_SIGNED 0
    parameter \A_WIDTH 2
    parameter \B_SIGNED 0
    parameter \B_WIDTH 2
    parameter \Y_WIDTH 1
    connect \A \state
    connect \B 2'01
    connect \Y $eq$state$2_y
  end
  attribute \gohard.path "tb.dut.p_state"
  attribute \src "rtl/fsm.vhd:35.11-35.23"
  cell $eq $eq$state$3
    parameter \A_SIGNED 0
    parameter \A_WIDTH 2
    parameter \B_SIGNED 0
    parameter \B_WIDTH 2
    parameter \Y_WIDTH 1
    connect \A \state
    connect \B 2'10
    connect \Y $eq$state$3_y
  end
  attribute \gohard.path "tb.dut.p_state"
  attribute \src "rtl/fsm.vhd:28.13-28.29"
  cell $mux $mux$state
    parameter \WIDTH 2
    connect \A \state
    connect \B 2'01
    connect \S \go
    connect \Y $mux$state_y
  end
  attribute \gohard.path "tb.dut.p_state"
  attribute \src "rtl/fsm.vhd:32.13-32.31"
  cell $mux $mux$state$2
    parameter \WIDTH 2
    connect \A \state
    connect \B 2'10
    connect \S \stop
    connect \Y $mux$state$2_y
  end
  attribute \gohard.path "tb.dut.p_state"
  attribute \src "rtl/fsm.vhd:26.9-26.22"
  cell $pmux $pmux$state
    parameter \S_WIDTH 3
    parameter \WIDTH 2
    connect \A 2'x
    connect \B { 2'00 $mux$state$2_y $mux$state_y }
    connect \S { $eq$state$3_y $eq$state$2_y $eq$state_y }
    connect \Y $pmux$state_y
  end
  connect \busy $eq$busy_y
end
