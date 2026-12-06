// The Cognito pool's password policy, checked before sending so the form can say what is missing.
export const passwordPolicyText = '12文字以上で、英大文字・英小文字・数字・記号を含めてください。空白は使えません。'

export function meetsPasswordPolicy(password: string) {
  return password.length >= 12 && /[a-z]/.test(password) && /[A-Z]/.test(password) && /[0-9]/.test(password) && /[\p{P}\p{S}]/u.test(password) && !/\s/.test(password)
}
