autoidx 1
attribute \src "rtl/counter.vhd:5.8-5.25"
module \counter
  wire input 1 \clk
  wire input 2 \rst_n
  wire input 3 \en
  wire width 4 output 4 \count
  attribute \init 4'0000
  wire width 4 \q
  wire width 4 $add$q_y
  attribute \gohard.path "p_count"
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
