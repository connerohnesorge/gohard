-- Encodings of state registers by attribute.
library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (
    clk, rst, go, stop : in  std_ulogic;
    busy               : out std_ulogic_vector(9 downto 0);
    order              : out std_ulogic
  );
end entity;

architecture rtl of top is
  type state_t is (idle, first, second, last);
  type gray_t is (idle, first, second, last);
  type short_t is (idle, run, done);
  attribute enum_encoding            : string;
  attribute enum_encoding of gray_t  : type is "00 01 11 10";
  attribute enum_encoding of short_t : type is "00 01";
  attribute fsm_encoding             : string;
  signal plain, user, hot, bin, aut, wrong : state_t;
  signal gray, gray_hot, gray_auto         : gray_t;
  signal short                             : short_t;
  attribute fsm_encoding of user      : signal is "user";
  attribute fsm_encoding of hot       : signal is "one-hot";
  attribute fsm_encoding of bin       : signal is "binary";
  attribute fsm_encoding of aut       : signal is "auto";
  attribute fsm_encoding of wrong     : signal is "sequential";
  attribute fsm_encoding of gray_hot  : signal is "one-hot";
  attribute fsm_encoding of gray_auto : signal is "auto";

  function step (s : state_t; go, stop : std_ulogic) return state_t is
  begin
    case s is
      when idle =>
        if go = '1' then
          return first;
        end if;
        return idle;
      when first =>
        return second;
      when second =>
        if stop = '1' then
          return last;
        elsif go = '1' then
          return first;
        end if;
        return second;
      when last =>
        return idle;
    end case;
  end function;
begin
  process (clk)
    variable g : state_t;
  begin
    if rising_edge(clk) then
      if rst = '1' then
        plain <= idle;
        user  <= idle;
        hot   <= idle;
        bin   <= idle;
        aut   <= first;
        wrong <= idle;
      else
        plain <= step(plain, go, stop);
        user  <= step(user, go, stop);
        hot   <= step(hot, go, stop);
        bin   <= step(bin, stop, go);
        aut   <= step(aut, stop, go);
        wrong <= step(wrong, go, stop);
      end if;
    end if;
  end process;

  process (clk, rst)
  begin
    if rst = '1' then
      gray      <= idle;
      gray_hot  <= second;
      gray_auto <= idle;
      short     <= idle;
    elsif rising_edge(clk) then
      case gray is
        when idle   => gray <= first;
        when first  => gray <= second;
        when second => gray <= last;
        when last   => gray <= idle;
      end case;
      if go = '1' then
        if gray_hot = last then
          gray_hot <= idle;
        else
          gray_hot <= gray_t'succ(gray_hot);
        end if;
      end if;
      case gray_auto is
        when idle   => gray_auto <= last;
        when first  => gray_auto <= idle;
        when second => gray_auto <= first;
        when last   => gray_auto <= second;
      end case;
      case short is
        when idle   => short <= run;
        when run    => short <= done;
        when others => short <= idle;
      end case;
    end if;
  end process;

  busy(0) <= '0' when plain = idle else '1';
  busy(1) <= '0' when user = idle else '1';
  busy(2) <= '1' when hot = last or hot = first else '0';
  busy(3) <= '1' when bin = last else '0';
  busy(4) <= '1' when aut = second else '0';
  busy(5) <= '0' when wrong = idle else '1';
  busy(6) <= '1' when gray = second else '0';
  busy(7) <= '0' when gray_hot = first else '1';
  busy(8) <= '1' when gray_auto = last else '0';
  busy(9) <= '1' when short = done else '0';
  order   <= '1' when hot < second else '0';
end architecture;
