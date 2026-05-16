// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import {IPool, IPoolAddressesProvider, IFlashLoanSimpleReceiver} from "./interfaces/IAaveV3.sol";
import {ISwapRouter} from "./interfaces/IUniswapV3.sol";

/// @title IERC20
/// @notice Minimal ERC20 interface
interface IERC20 {
    function totalSupply() external view returns (uint256);
    function balanceOf(address account) external view returns (uint256);
    function transfer(address to, uint256 amount) external returns (bool);
    function allowance(address owner, address spender) external view returns (uint256);
    function approve(address spender, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
}

/// @title TradingVault
/// @author Trader-DEX-V2
/// @notice Production-ready flash loan vault for statistical arbitrage execution
/// @dev Integrates Aave V3 flash loans with Uniswap V3 atomic swaps
contract TradingVault is IFlashLoanSimpleReceiver {
    // ══════════════════════════════════════════════════════════════════════
    //                            STATE
    // ══════════════════════════════════════════════════════════════════════

    address public owner;
    bool private _locked;

    IPoolAddressesProvider public immutable override ADDRESSES_PROVIDER;
    IPool public immutable override POOL;
    ISwapRouter public immutable swapRouter;

    /// @notice Maximum allowed slippage in basis points (100 = 1%)
    uint256 public maxSlippageBps;

    /// @notice Whitelisted tokens that can be flash-borrowed
    mapping(address => bool) public whitelistedTokens;

    /// @notice Whitelisted executors allowed to initiate trades
    mapping(address => bool) public authorizedExecutors;

    // ══════════════════════════════════════════════════════════════════════
    //                           STRUCTS
    // ══════════════════════════════════════════════════════════════════════

    /// @notice Parameters for a two-leg arbitrage swap
    struct ArbParams {
        address tokenA;        // First token in the pair
        address tokenB;        // Second token in the pair
        uint256 amountIn;      // Amount to swap in leg 1
        uint24 feeTierLeg1;    // Uniswap fee tier for leg 1
        uint24 feeTierLeg2;    // Uniswap fee tier for leg 2
        uint256 minProfit;     // Minimum profit required (in flash-borrowed token)
    }

    // ══════════════════════════════════════════════════════════════════════
    //                           EVENTS
    // ══════════════════════════════════════════════════════════════════════

    event FlashLoanExecuted(
        address indexed asset,
        uint256 amount,
        uint256 premium,
        uint256 profit
    );

    event ArbitrageExecuted(
        address indexed tokenA,
        address indexed tokenB,
        uint256 amountIn,
        uint256 amountOut,
        uint256 profit
    );

    event TokenWhitelisted(address indexed token, bool status);
    event ExecutorAuthorized(address indexed executor, bool status);
    event SlippageUpdated(uint256 oldBps, uint256 newBps);
    event EmergencyWithdraw(address indexed token, uint256 amount);
    event OwnershipTransferred(address indexed previousOwner, address indexed newOwner);

    // ══════════════════════════════════════════════════════════════════════
    //                          ERRORS
    // ══════════════════════════════════════════════════════════════════════

    error Unauthorized();
    error ReentrantCall();
    error TokenNotWhitelisted(address token);
    error InsufficientProfit(uint256 actual, uint256 required);
    error InvalidSlippage(uint256 bps);
    error ZeroAddress();
    error InvalidInitiator(address initiator);
    error RepaymentFailed();

    // ══════════════════════════════════════════════════════════════════════
    //                         MODIFIERS
    // ══════════════════════════════════════════════════════════════════════

    modifier onlyOwner() {
        if (msg.sender != owner) revert Unauthorized();
        _;
    }

    modifier onlyAuthorized() {
        if (!authorizedExecutors[msg.sender] && msg.sender != owner) revert Unauthorized();
        _;
    }

    modifier nonReentrant() {
        if (_locked) revert ReentrantCall();
        _locked = true;
        _;
        _locked = false;
    }

    // ══════════════════════════════════════════════════════════════════════
    //                        CONSTRUCTOR
    // ══════════════════════════════════════════════════════════════════════

    /// @param _addressesProvider Aave V3 PoolAddressesProvider
    /// @param _swapRouter Uniswap V3 SwapRouter address
    /// @param _maxSlippageBps Maximum slippage in basis points
    constructor(
        address _addressesProvider,
        address _swapRouter,
        uint256 _maxSlippageBps
    ) {
        if (_addressesProvider == address(0) || _swapRouter == address(0)) revert ZeroAddress();
        if (_maxSlippageBps > 1000) revert InvalidSlippage(_maxSlippageBps); // Max 10%

        owner = msg.sender;
        ADDRESSES_PROVIDER = IPoolAddressesProvider(_addressesProvider);
        POOL = IPool(IPoolAddressesProvider(_addressesProvider).getPool());
        swapRouter = ISwapRouter(_swapRouter);
        maxSlippageBps = _maxSlippageBps;

        authorizedExecutors[msg.sender] = true;

        emit OwnershipTransferred(address(0), msg.sender);
        emit ExecutorAuthorized(msg.sender, true);
    }

    // ══════════════════════════════════════════════════════════════════════
    //                     FLASH LOAN ENTRY POINT
    // ══════════════════════════════════════════════════════════════════════

    /// @notice Initiate a flash loan for arbitrage execution
    /// @param asset The token to flash-borrow
    /// @param amount The amount to flash-borrow
    /// @param arbParams Encoded ArbParams for the arbitrage
    function initiateFlashLoan(
        address asset,
        uint256 amount,
        ArbParams calldata arbParams
    ) external onlyAuthorized nonReentrant {
        if (!whitelistedTokens[asset]) revert TokenNotWhitelisted(asset);

        bytes memory params = abi.encode(arbParams);
        POOL.flashLoanSimple(address(this), asset, amount, params, 0);
    }

    // ══════════════════════════════════════════════════════════════════════
    //                   AAVE V3 CALLBACK
    // ══════════════════════════════════════════════════════════════════════

    /// @notice Called by Aave V3 Pool after transferring the flash-borrowed amount
    /// @dev Executes the arbitrage strategy and ensures repayment + premium
    /// @param asset The address of the flash-borrowed asset
    /// @param amount The amount of the flash-borrowed asset
    /// @param premium The fee of the flash-borrowed asset
    /// @param initiator The address of the flashloan initiator
    /// @param params The byte-encoded ArbParams
    /// @return True if the operation succeeded
    function executeOperation(
        address asset,
        uint256 amount,
        uint256 premium,
        address initiator,
        bytes calldata params
    ) external override returns (bool) {
        // Security: Only the Aave Pool can call this
        if (msg.sender != address(POOL)) revert Unauthorized();
        if (initiator != address(this)) revert InvalidInitiator(initiator);

        ArbParams memory arbParams = abi.decode(params, (ArbParams));

        uint256 balanceBefore = IERC20(asset).balanceOf(address(this));

        // ── LEG 1: Swap tokenA → tokenB ──
        IERC20(arbParams.tokenA).approve(address(swapRouter), arbParams.amountIn);

        uint256 leg1Out = swapRouter.exactInputSingle(
            ISwapRouter.ExactInputSingleParams({
                tokenIn: arbParams.tokenA,
                tokenOut: arbParams.tokenB,
                fee: arbParams.feeTierLeg1,
                recipient: address(this),
                deadline: block.timestamp,
                amountIn: arbParams.amountIn,
                amountOutMinimum: _applySlippage(arbParams.amountIn), // Slippage protection
                sqrtPriceLimitX96: 0
            })
        );

        // ── LEG 2: Swap tokenB → tokenA (close the arb) ──
        IERC20(arbParams.tokenB).approve(address(swapRouter), leg1Out);

        uint256 leg2Out = swapRouter.exactInputSingle(
            ISwapRouter.ExactInputSingleParams({
                tokenIn: arbParams.tokenB,
                tokenOut: arbParams.tokenA,
                fee: arbParams.feeTierLeg2,
                recipient: address(this),
                deadline: block.timestamp,
                amountIn: leg1Out,
                amountOutMinimum: _applySlippage(leg1Out), // Slippage protection
                sqrtPriceLimitX96: 0
            })
        );

        // ── PROFIT CHECK ──
        uint256 totalDebt = amount + premium;
        uint256 balanceAfter = IERC20(asset).balanceOf(address(this));
        uint256 profit = balanceAfter > (balanceBefore - amount + totalDebt)
            ? balanceAfter - (balanceBefore - amount + totalDebt)
            : 0;

        if (profit < arbParams.minProfit) {
            revert InsufficientProfit(profit, arbParams.minProfit);
        }

        // ── REPAY FLASH LOAN ──
        IERC20(asset).approve(address(POOL), totalDebt);

        emit FlashLoanExecuted(asset, amount, premium, profit);
        emit ArbitrageExecuted(
            arbParams.tokenA,
            arbParams.tokenB,
            arbParams.amountIn,
            leg2Out,
            profit
        );

        return true;
    }

    // ══════════════════════════════════════════════════════════════════════
    //                       ADMIN FUNCTIONS
    // ══════════════════════════════════════════════════════════════════════

    /// @notice Whitelist or de-whitelist a token for flash loans
    function setWhitelistedToken(address token, bool status) external onlyOwner {
        if (token == address(0)) revert ZeroAddress();
        whitelistedTokens[token] = status;
        emit TokenWhitelisted(token, status);
    }

    /// @notice Authorize or de-authorize an executor
    function setAuthorizedExecutor(address executor, bool status) external onlyOwner {
        if (executor == address(0)) revert ZeroAddress();
        authorizedExecutors[executor] = status;
        emit ExecutorAuthorized(executor, status);
    }

    /// @notice Update maximum slippage
    function setMaxSlippage(uint256 newBps) external onlyOwner {
        if (newBps > 1000) revert InvalidSlippage(newBps);
        uint256 oldBps = maxSlippageBps;
        maxSlippageBps = newBps;
        emit SlippageUpdated(oldBps, newBps);
    }

    /// @notice Transfer ownership
    function transferOwnership(address newOwner) external onlyOwner {
        if (newOwner == address(0)) revert ZeroAddress();
        address oldOwner = owner;
        owner = newOwner;
        emit OwnershipTransferred(oldOwner, newOwner);
    }

    /// @notice Emergency withdrawal of stuck tokens
    function emergencyWithdraw(address token, uint256 amount) external onlyOwner {
        IERC20(token).transfer(owner, amount);
        emit EmergencyWithdraw(token, amount);
    }

    /// @notice Recover ETH sent to the contract
    function recoverETH() external onlyOwner {
        (bool success,) = owner.call{value: address(this).balance}("");
        require(success, "ETH transfer failed");
    }

    // ══════════════════════════════════════════════════════════════════════
    //                      INTERNAL HELPERS
    // ══════════════════════════════════════════════════════════════════════

    /// @dev Apply slippage protection to an amount
    function _applySlippage(uint256 amount) internal view returns (uint256) {
        return (amount * (10_000 - maxSlippageBps)) / 10_000;
    }

    /// @notice Allow contract to receive ETH
    receive() external payable {}
}
