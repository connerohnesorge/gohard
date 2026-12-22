autoidx 1
module \fsm
  wire input 1 \clk
  wire input 2 \rst
  wire input 3 \go
  wire input 4 \stop
  wire output 5 \busy
  attribute \init 2'00
  attribute \fsm_encoding "user"
  wire width 2 \state
  wire $eq$busy_y
  wire $eq$state_y
  wire $eq$state$2_y
  wire $eq$state$3_y
  wire width 2 $mux$state_y
  wire width 2 $mux$state$2_y
  wire width 2 $pmux$state_y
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
  cell $mux $mux$state
    parameter \WIDTH 2
    connect \A \state
    connect \B 2'01
    connect \S \go
    connect \Y $mux$state_y
  end
  cell $mux $mux$state$2
    parameter \WIDTH 2
    connect \A \state
    connect \B 2'10
    connect \S \stop
    connect \Y $mux$state$2_y
  end
  cell $pmux $pmux$state
    parameter \S_WIDTH 3
    parameter \WIDTH 2
    connect \A 2'xx
    connect \B { 2'00 $mux$state$2_y $mux$state_y }
    connect \S { $eq$state$3_y $eq$state$2_y $eq$state_y }
    connect \Y $pmux$state_y
  end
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
  connect \busy $eq$busy_y
end
